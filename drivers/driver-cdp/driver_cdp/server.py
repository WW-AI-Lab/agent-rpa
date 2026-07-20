"""BrowserNode gRPC server（driver-cdp T2）。

作为受控子进程经 gRPC over UDS 挂到 Go 控制面（对应 spec "受控子进程" 与 tasks 2.3）。
方法实现委派到 perception/humanize/selfcheck 等模块；本文件负责装配、生命周期、
Warming→SelfCheck→Ready 收口（tasks 3.1 / 4.4）与把内部错误映射为 gRPC status
（不泄漏 traceback/明文）。
"""

from __future__ import annotations

import json
import logging
import math
import os
import signal
import threading
import time
import uuid
from concurrent import futures

import grpc

from . import ocr as ocr_mod
from . import perception
from .behavior import BiomechanicalSampler, params_from_proto
from .browser import launch_browser
from .errors import (
    ChromeNotFoundError,
    DriverError,
    EscalationRequired,
    SessionNotFoundError,
)
from . import escalation as escalation_mod
from . import fingerprint as fingerprint_mod
from . import humanize
from .proto import browsernode_pb2 as pb
from .proto import browsernode_pb2_grpc as pb_grpc
from .selfcheck import SelfChecker
from .session import Session
from .vault import EnvSecretResolver, is_secret_ref

_LOG = logging.getLogger("driver_cdp.server")

_TIER_T2 = pb.Tier.TIER_T2


class _ActionInterrupted(RuntimeError):
    """长输入在下一事件前发现租约失效。"""

    def __init__(self, terminal_state, error_code, *, retryable=False):
        super().__init__(str(error_code))
        self.terminal_state = terminal_state
        self.error_code = error_code
        self.retryable = retryable


def _stage(phase):
    return pb.ActionStage(phase=phase, timestamp_ms=int(time.time() * 1000))


def _context_cancelled(context) -> bool:
    active = getattr(context, "is_active", None)
    return callable(active) and not active()


def _input_path(session):
    path = getattr(session, "last_injection_path", "")
    if path == "os_level":
        return pb.ACTION_INPUT_PATH_NATIVE_OS
    if path == "cdp_fallback":
        return pb.ACTION_INPUT_PATH_CDP_FALLBACK
    return pb.ACTION_INPUT_PATH_UNKNOWN


class _GuardedSynth:
    """在既有 humanize 循环的每一采样片段前执行安全检查。

    这样不复制输入实现，也能让取消、deadline、epoch 或焦点漂移中止尚未
    注入的轨迹/按键。计数只统计已交给 injector 的采样片段。
    """

    def __init__(self, delegate, guard):
        self._delegate = delegate
        self._guard = guard
        self.yielded_pointer = 0
        self.yielded_keys = 0

    def __getattr__(self, name):
        return getattr(self._delegate, name)

    def sample_pointer_path(self, *args, **kwargs):
        samples = self._delegate.sample_pointer_path(*args, **kwargs)

        def guarded():
            emitted = False
            for sample in samples:
                self._guard(require_focus=False)
                emitted = True
                self.yielded_pointer += 1
                yield sample
            # 不允许空轨迹绕过逐片段 guard 后直接 press/release。
            if not emitted:
                self._guard(require_focus=False)
                raise _ActionInterrupted(
                    pb.ACTION_TERMINAL_STATE_FAILED,
                    pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
                    retryable=True,
                )

        return guarded()

    def sample_typing(self, *args, **kwargs):
        samples = self._delegate.sample_typing(*args, **kwargs)

        def guarded():
            for sample in samples:
                self._guard(require_focus=True)
                self.yielded_keys += 1
                yield sample

        return guarded()


def _abort(context, code, message):
    context.abort(code, message)


_PAGE_STATUS = {
    perception.PAGE_READY: pb.PAGE_STATE_STATUS_READY,
    perception.PAGE_DEGRADED: pb.PAGE_STATE_STATUS_DEGRADED,
    perception.PAGE_UNSTABLE: pb.PAGE_STATE_STATUS_UNSTABLE,
}

_CHANNEL_AVAILABILITY = {
    perception.CHANNEL_AVAILABLE: pb.SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE,
    perception.CHANNEL_NOT_REQUESTED: pb.SNAPSHOT_CHANNEL_AVAILABILITY_NOT_REQUESTED,
    perception.CHANNEL_UNSUPPORTED: pb.SNAPSHOT_CHANNEL_AVAILABILITY_UNSUPPORTED,
    "timeout": pb.SNAPSHOT_CHANNEL_AVAILABILITY_TIMEOUT,
    perception.CHANNEL_ERROR: pb.SNAPSHOT_CHANNEL_AVAILABILITY_ERROR,
    perception.CHANNEL_UNSTABLE: pb.SNAPSHOT_CHANNEL_AVAILABILITY_UNSTABLE,
}

_BLOCKER_KIND = {
    "login": pb.BLOCKER_KIND_LOGIN_REQUIRED,
    "login_required": pb.BLOCKER_KIND_LOGIN_REQUIRED,
    "captcha": pb.BLOCKER_KIND_CAPTCHA,
    "challenge": pb.BLOCKER_KIND_CHALLENGE,
    "global_modal": pb.BLOCKER_KIND_GLOBAL_MODAL,
    "page_error": pb.BLOCKER_KIND_PAGE_ERROR,
    "loading": pb.BLOCKER_KIND_LOADING,
    "conflict": pb.BLOCKER_KIND_CONFLICT,
}

_EXTRACTION_STATUS = {
    perception.EXTRACTION_SUCCEEDED: pb.EXTRACTION_STATUS_SUCCEEDED,
    perception.EXTRACTION_PARTIAL: pb.EXTRACTION_STATUS_PARTIAL,
    perception.EXTRACTION_FAILED: pb.EXTRACTION_STATUS_FAILED,
}

_EXTRACTION_DIAGNOSTIC = {
    perception.DIAG_REQUIRED_FIELD_MISSING: pb.EXTRACTION_DIAGNOSTIC_CODE_REQUIRED_FIELD_MISSING,
    perception.DIAG_TYPE_CONVERSION_FAILED: pb.EXTRACTION_DIAGNOSTIC_CODE_TYPE_CONVERSION_FAILED,
    perception.DIAG_SCHEMA_UNSUPPORTED: pb.EXTRACTION_DIAGNOSTIC_CODE_SCHEMA_UNSUPPORTED,
    perception.DIAG_DOM_MISSING: pb.EXTRACTION_DIAGNOSTIC_CODE_DOM_MISSING,
    perception.DIAG_SNAPSHOT_UNSTABLE: pb.EXTRACTION_DIAGNOSTIC_CODE_SNAPSHOT_UNSTABLE,
    perception.DIAG_STALE_SNAPSHOT: pb.EXTRACTION_DIAGNOSTIC_CODE_STALE_SNAPSHOT,
    perception.DIAG_SIZE_LIMIT: pb.EXTRACTION_DIAGNOSTIC_CODE_SIZE_LIMIT,
}

_EXTRACTION_SOURCE = {
    perception.SOURCE_TEXT: pb.EXTRACTION_SOURCE_KIND_TEXT,
    perception.SOURCE_ATTRIBUTE: pb.EXTRACTION_SOURCE_KIND_ATTRIBUTE,
}


def _box_to_proto(box):
    return pb.BoundingBox(x=box[0], y=box[1], width=box[2], height=box[3])


def _candidate_safety(node):
    reasons = []
    if node.box[2] <= 0 or node.box[3] <= 0:
        reasons.append(pb.CANDIDATE_EXCLUSION_REASON_INVALID_BBOX)
    if not node.in_viewport:
        reasons.append(pb.CANDIDATE_EXCLUSION_REASON_OUTSIDE_VIEWPORT)
    if not node.visible:
        reasons.append(pb.CANDIDATE_EXCLUSION_REASON_NOT_VISIBLE)
    if node.occluded:
        reasons.append(pb.CANDIDATE_EXCLUSION_REASON_OCCLUDED)
    if node.disabled:
        reasons.append(pb.CANDIDATE_EXCLUSION_REASON_DISABLED)
    if not node.actionable:
        reasons.append(pb.CANDIDATE_EXCLUSION_REASON_NOT_ACTIONABLE)
    safety = (
        pb.CANDIDATE_SAFETY_SAFE
        if not reasons
        else pb.CANDIDATE_SAFETY_BLOCKED
    )
    return safety, reasons


def _ax_node_to_proto(node):
    safety, reasons = _candidate_safety(node)
    return pb.AxNode(
        ref=pb.ElementRef(
            id=node.ref_id,
            snapshot_id=node.snapshot_id,
            epoch=node.epoch,
            source_channels=node.source_channels,
        ),
        role=node.role,
        name=node.name,
        box=_box_to_proto(node.box),
        snapshot_id=node.snapshot_id,
        epoch=node.epoch,
        visible=node.visible,
        occluded=node.occluded,
        in_viewport=node.in_viewport,
        disabled=node.disabled,
        actionable=node.actionable,
        modal_depth=node.modal_depth,
        source_channels=node.source_channels,
        candidate_safety=safety,
        exclusion_reasons=reasons,
    )


def _page_state_to_proto(state, nodes=()):
    blockers = []
    conflicts = []
    for signal in state.raw_signals:
        if signal.kind == "document_replaced":
            conflicts.append(
                pb.PageConflict(
                    kind=pb.PAGE_CONFLICT_KIND_DOCUMENT_REPLACED,
                    channels=signal.evidence_channels,
                    reason=signal.reason,
                    box=_box_to_proto(signal.box),
                )
            )
            continue
        kind = _BLOCKER_KIND.get(signal.kind, pb.BLOCKER_KIND_UNKNOWN)
        blockers.append(
            pb.PageBlocker(
                kind=kind,
                # Driver 只提供可复核原始证据；是否阻断由 sensing 统一分类。
                blocking=False,
                reason=signal.reason,
                box=_box_to_proto(signal.box),
                evidence_channels=signal.evidence_channels,
            )
        )

    reason_counts = {}
    safe = blocked = unknown = 0
    for node in nodes:
        safety, reasons = _candidate_safety(node)
        if safety == pb.CANDIDATE_SAFETY_SAFE:
            safe += 1
        elif safety == pb.CANDIDATE_SAFETY_BLOCKED:
            blocked += 1
        else:
            unknown += 1
        for reason in reasons:
            reason_counts[reason] = reason_counts.get(reason, 0) + 1

    status = _PAGE_STATUS.get(state.status, pb.PAGE_STATE_STATUS_UNKNOWN)

    return pb.PageState(
        status=status,
        snapshot_id=state.snapshot_id,
        epoch=state.epoch,
        url=state.url,
        title=state.title,
        document_identity=state.document_identity,
        captured_at_ms=state.captured_at_ms,
        channels=[
            pb.SnapshotChannelStatus(
                channel=item.channel,
                availability=_CHANNEL_AVAILABILITY.get(
                    item.availability,
                    pb.SNAPSHOT_CHANNEL_AVAILABILITY_UNKNOWN,
                ),
                error_code=item.error_code,
                payload_hash=item.payload_hash,
                snapshot_id=item.snapshot_id,
                epoch=item.epoch,
            )
            for item in state.channels
        ],
        blockers=blockers,
        modals=[
            pb.ModalSignal(
                id=item.signal_id,
                box=_box_to_proto(item.box),
                depth=item.depth,
                visible=item.visible,
                login=item.login,
                challenge=item.challenge,
                **{"global": item.global_modal},
            )
            for item in state.modals
        ],
        conflicts=conflicts,
        candidates=pb.CandidateSafetySummary(
            total=len(nodes),
            safe=safe,
            blocked=blocked,
            unknown=unknown,
            excluded=[
                pb.CandidateExclusionCount(reason=reason, count=count)
                for reason, count in sorted(reason_counts.items())
            ],
        ),
        blocked=False,
        primary_reason="",
        degraded=state.degraded,
    )


def _snapshot_to_proto(data):
    ax_nodes = [_ax_node_to_proto(node) for node in data.nodes]
    snapshot = pb.MultimodalSnapshot(
        ax_tree=ax_nodes,
        page_state=_page_state_to_proto(data.page_state, data.nodes),
    )
    if data.screenshot_png:
        snapshot.screenshot.CopyFrom(
            pb.Screenshot(
                data=data.screenshot_png,
                mime_type="image/png",
                device_pixel_ratio=data.dpr,
                snapshot_id=data.page_state.snapshot_id,
                epoch=data.page_state.epoch,
            )
        )
    if data.dom_summary is not None:
        snapshot.dom_summary = data.dom_summary
    for span in data.ocr:
        snapshot.ocr.append(
            pb.OcrText(
                text=span.text,
                box=_box_to_proto(span.box),
                snapshot_id=data.page_state.snapshot_id,
                epoch=data.page_state.epoch,
            )
        )
    for signal in data.network:
        snapshot.network.append(
            pb.NetworkSignal(
                url=signal.url,
                kind=signal.kind,
                phase=signal.phase,
                method=signal.method,
                status=signal.status,
                request_id=signal.request_id,
                timestamp_ms=signal.timestamp_ms,
                snapshot_id=data.page_state.snapshot_id,
                epoch=data.page_state.epoch,
            )
        )
    return snapshot


def _extraction_to_proto(result):
    return pb.ExtractResponse(
        data=pb.StructuredData(json=result.data_json()),
        status=_EXTRACTION_STATUS.get(result.status, pb.EXTRACTION_STATUS_UNKNOWN),
        diagnostics=[
            pb.ExtractionDiagnostic(
                code=_EXTRACTION_DIAGNOSTIC.get(
                    item.code,
                    pb.EXTRACTION_DIAGNOSTIC_CODE_UNKNOWN,
                ),
                field_path=item.field_path,
                message=item.message,
            )
            for item in result.diagnostics
        ],
        provenance=[
            pb.FieldProvenance(
                field_path=item.field_path,
                source_locator=item.source_locator,
                ref=pb.ElementRef(
                    id=item.ref_id,
                    snapshot_id=item.snapshot_id,
                    epoch=item.epoch,
                    source_channels=[item.source_channel],
                ),
                source_channel=item.source_channel,
                source_kind=_EXTRACTION_SOURCE.get(
                    item.source_kind,
                    pb.EXTRACTION_SOURCE_KIND_UNKNOWN,
                ),
                attribute=item.attribute,
                conversion=item.conversion,
                snapshot_id=item.snapshot_id,
                epoch=item.epoch,
            )
            for item in result.provenance
        ],
        page_state=_page_state_to_proto(result.page_state),
    )


_NATIVE_SELECT_PREPARE_JS = r"""
(() => {
  /* native-select-prepare */
  const candidates = %s;
  const selector = %s;
  const byText = (text) => {
    const wanted = String(text || '').trim().toLowerCase();
    for (const n of document.querySelectorAll('select, [role=combobox]')) {
      const label = (n.innerText || n.getAttribute('aria-label') || '').trim().toLowerCase();
      if (label === wanted || label.includes(wanted)) return n;
    }
    return null;
  };
  const resolve = () => {
    for (const [modality, value] of candidates) {
      try {
        if (modality === 3 || modality === 2) {
          const el = document.querySelector(value); if (el) return el;
        } else if (modality === 4) {
          const r = document.evaluate(value, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null);
          if (r.singleNodeValue) return r.singleNodeValue;
        } else {
          const parts = String(value).split(':');
          const el = byText(parts.length > 1 ? parts.slice(1).join(':') : value);
          if (el) return el;
        }
      } catch (e) {}
    }
    return null;
  };
  const el = resolve();
  if (!el || (el.tagName || '').toLowerCase() !== 'select' || el.disabled) {
    return {ok:false, error:'not_select', events:0};
  }
  const options = Array.from(el.options || []);
  let matches = [];
  if (selector.kind === 'value') {
    matches = options.filter(o => o.value === String(selector.selected));
  } else if (selector.kind === 'label') {
    const wanted = String(selector.selected).trim();
    matches = options.filter(o => String(o.label || o.textContent || '').trim() === wanted);
  } else if (selector.kind === 'index') {
    const idx = Number(selector.selected);
    if (Number.isInteger(idx) && idx >= 0 && idx < options.length) matches = [options[idx]];
  }
  if (matches.length !== 1 || matches[0].disabled) {
    return {ok:false, error:matches.length > 1 ? 'ambiguous_option' : 'option_not_found', events:0};
  }
  const option = matches[0];
  return {ok:true, value:String(option.value), index:Number(option.index)};
})()
"""

_NATIVE_SELECT_COMMIT_JS = r"""
(() => {
  /* native-select-commit */
  const candidates = %s;
  const expected = %s;
  const selector = expected;
  const byText = (text) => {
    const wanted = String(text || '').trim().toLowerCase();
    for (const n of document.querySelectorAll('select, [role=combobox]')) {
      const label = (n.innerText || n.getAttribute('aria-label') || '').trim().toLowerCase();
      if (label === wanted || label.includes(wanted)) return n;
    }
    return null;
  };
  let el = null;
  for (const [modality, value] of candidates) {
    try {
      if (modality === 3 || modality === 2) el = document.querySelector(value);
      else if (modality === 4) {
        const r = document.evaluate(value, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null);
        el = r.singleNodeValue;
      } else {
        const parts = String(value).split(':');
        el = byText(parts.length > 1 ? parts.slice(1).join(':') : value);
      }
      if (el) break;
    } catch (e) {}
  }
  if (!el || (el.tagName || '').toLowerCase() !== 'select' || el.disabled) {
    return {ok:false, error:'not_select', events:0};
  }
  const options = Array.from(el.options || []);
  const option = options[Number(selector.index)];
  if (!option || option.disabled || String(option.value) !== String(selector.value)) {
    return {ok:false, error:'option_changed', events:0};
  }
  el.focus();
  el.selectedIndex = option.index;
  el.dispatchEvent(new Event('input', {bubbles:true, composed:true}));
  el.dispatchEvent(new Event('change', {bubbles:true, composed:true}));
  return {
    ok:true,
    value:String(el.value),
    index:Number(el.selectedIndex),
    inputEvents:1,
    changeEvents:1,
    verified:el.selectedIndex === option.index && String(el.value) === String(option.value)
  };
})()
"""

_SCROLL_INTO_VIEW_PLAN_JS = r"""
(() => {
  /* segmented-scroll-into-view-plan */
  const candidates = %s;
  const resolve = () => {
    for (const [modality, value] of candidates) {
      try {
        if (modality === 3 || modality === 2) { const el = document.querySelector(value); if (el) return el; }
        if (modality === 4) {
          const r = document.evaluate(value, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null);
          if (r.singleNodeValue) return r.singleNodeValue;
        }
      } catch (e) {}
    }
    return null;
  };
  const el = resolve();
  if (!el || !el.isConnected) return {ok:false};
  const target = el.getBoundingClientRect();
  // 留出一个小的 CSS-pixel 内边距，避免 HiDPI/sub-pixel 布局在边界处
  // 反复得到不足 1px、又会被 scrollBy 量化掉的 delta。最终仍由
  // inspect_action_target 做可见性、遮挡和可操作性复核。
  const margin = 8, epsilon = 1;
  const deltaFor = (bounds) => ({
    dx: target.left < bounds.left - epsilon ? target.left - (bounds.left + margin) :
        target.right > bounds.right + epsilon ? target.right - (bounds.right - margin) : 0,
    dy: target.top < bounds.top - epsilon ? target.top - (bounds.top + margin) :
        target.bottom > bounds.bottom + epsilon ? target.bottom - (bounds.bottom - margin) : 0
  });
  for (let node = el.parentElement; node; node = node.parentElement) {
    const style = getComputedStyle(node);
    const scrollable = /(auto|scroll|overlay)/.test(style.overflow + style.overflowX + style.overflowY)
      && (node.scrollHeight > node.clientHeight || node.scrollWidth > node.clientWidth);
    if (!scrollable) continue;
    const bounds = node.getBoundingClientRect();
    const delta = deltaFor(bounds);
    if (delta.dx || delta.dy) return {ok:true, inViewport:false, ...delta, root:false};
  }
  const viewport = {left:0, top:0, right:innerWidth, bottom:innerHeight};
  const delta = deltaFor(viewport);
  return {ok:true, inViewport:!(delta.dx || delta.dy), ...delta, root:true};
})()
"""

_SCROLL_INTO_VIEW_STEP_JS = r"""
(() => {
  /* segmented-scroll-into-view-step */
  const candidates = %s;
  const dx = %s, dy = %s;
  let el = null;
  for (const [modality, value] of candidates) {
    try {
      if (modality === 3 || modality === 2) el = document.querySelector(value);
      else if (modality === 4) {
        const r = document.evaluate(value, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null);
        el = r.singleNodeValue;
      }
      if (el) break;
    } catch (e) {}
  }
  if (!el || !el.isConnected) return {ok:false};
  const target = el.getBoundingClientRect();
  const needsMove = (bounds) => target.left < bounds.left || target.right > bounds.right ||
      target.top < bounds.top || target.bottom > bounds.bottom;
  let scrollTarget = null;
  for (let node = el.parentElement; node; node = node.parentElement) {
    const style = getComputedStyle(node);
    const scrollable = /(auto|scroll|overlay)/.test(style.overflow + style.overflowX + style.overflowY)
      && (node.scrollHeight > node.clientHeight || node.scrollWidth > node.clientWidth);
    if (scrollable && needsMove(node.getBoundingClientRect())) {
      scrollTarget = node;
      break;
    }
  }
  if (scrollTarget) scrollTarget.scrollBy(dx, dy);
  else window.scrollBy(dx, dy);
  return {ok:true, rootX:Number(window.scrollX), rootY:Number(window.scrollY)};
})()
"""

_SCROLL_METRICS_JS = r"""
(() => {
  const candidates = %s;
  let el = null;
  for (const [modality, value] of candidates) {
    try {
      if (modality === 3 || modality === 2) el = document.querySelector(value);
      else if (modality === 4) {
        const r = document.evaluate(value, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null);
        el = r.singleNodeValue;
      }
      if (el) break;
    } catch (e) {}
  }
  if (candidates.length && (!el || !el.isConnected)) return {ok:false};
  const root = document.scrollingElement || document.documentElement;
  const target = el || root;
  return {
    ok:true,
    x:Number(el ? target.scrollLeft : window.scrollX),
    y:Number(el ? target.scrollTop : window.scrollY),
    viewportWidth:Number(el ? target.clientWidth : innerWidth),
    viewportHeight:Number(el ? target.clientHeight : innerHeight),
    pageWidth:Number(el ? target.clientWidth : root.clientWidth),
    pageHeight:Number(el ? target.clientHeight : root.clientHeight),
    rootX:Number(window.scrollX), rootY:Number(window.scrollY)
  };
})()
"""

_SCROLL_STEP_JS = r"""
(() => {
  const candidates = %s;
  const dx = %s, dy = %s;
  let el = null;
  for (const [modality, value] of candidates) {
    try {
      if (modality === 3 || modality === 2) el = document.querySelector(value);
      else if (modality === 4) {
        const r = document.evaluate(value, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null);
        el = r.singleNodeValue;
      }
      if (el) break;
    } catch (e) {}
  }
  if (candidates.length && (!el || !el.isConnected)) return {ok:false};
  const root = document.scrollingElement || document.documentElement;
  if (el) el.scrollBy({left:dx, top:dy, behavior:'auto'});
  else window.scrollBy({left:dx, top:dy, behavior:'auto'});
  return {
    ok:true,
    x:Number(el ? el.scrollLeft : window.scrollX),
    y:Number(el ? el.scrollTop : window.scrollY),
    rootX:Number(window.scrollX), rootY:Number(window.scrollY),
    viewportWidth:Number(el ? el.clientWidth : innerWidth),
    viewportHeight:Number(el ? el.clientHeight : innerHeight),
    pageWidth:Number(el ? el.clientWidth : root.clientWidth),
    pageHeight:Number(el ? el.clientHeight : root.clientHeight)
  };
})()
"""


class BrowserNodeService(pb_grpc.BrowserNodeServicer):
    """BrowserNode 契约实现（T2 裸 CDP over pipe）。"""

    def __init__(self, escalation_hook=None) -> None:
        self._sessions: dict[str, Session] = {}
        self._lock = threading.Lock()
        # 生产路径用生物力学采样；FallbackSampler 保留供回滚（tasks 7.8）。
        self._synth = BiomechanicalSampler()
        self._resolver = EnvSecretResolver()
        self._reporter = escalation_mod.EscalationReporter(hook=escalation_hook)

    # -- 内部辅助 --------------------------------------------------------

    def _get_session(self, session_id: str) -> Session:
        with self._lock:
            sess = self._sessions.get(session_id)
        if sess is None:
            raise SessionNotFoundError(f"未知 session: {session_id}")
        return sess

    def _resolve_page(self, session: Session, page_ref):
        if page_ref and page_ref.id:
            return session.get_page(page_ref.id)
        if session.default_page_id:
            return session.get_page(None)
        return None

    @staticmethod
    def _lease(session: Session, page):
        state = perception._page_epoch_state(session, page)
        return int(state.epoch), str(state.last_snapshot_id or "")

    @staticmethod
    def _new_outcome(action_id: str, expected_epoch: int, *, degraded: bool = False):
        return pb.ActionOutcome(
            action_id=action_id,
            terminal_state=pb.ACTION_TERMINAL_STATE_UNKNOWN,
            stages=[_stage(pb.ACTION_PHASE_ACCEPTED)],
            expected_epoch=expected_epoch,
            side_effect_state=pb.SIDE_EFFECT_STATE_NONE,
            navigation_state=pb.ACTION_NAVIGATION_STATE_NOT_STARTED,
            stability_state=pb.ACTION_STABILITY_STATE_NOT_WAITED,
            postcondition_state=pb.ACTION_POSTCONDITION_STATE_NOT_REQUESTED,
            input_path=pb.ACTION_INPUT_PATH_UNKNOWN,
            degraded=degraded,
        )

    @staticmethod
    def _reject(outcome, terminal_state, error_code, *, retryable=False):
        outcome.terminal_state = terminal_state
        outcome.error_code = error_code
        outcome.retryable = retryable
        outcome.side_effect_state = pb.SIDE_EFFECT_STATE_NONE
        outcome.input_event_count = 0
        return outcome

    def _guard_action(
        self,
        session: Session,
        page,
        element_ref: int,
        expected_epoch: int,
        deadline_unix_ms: int,
        context,
        *,
        require_focus: bool,
        expected_document: str = "",
        allow_out_of_view: bool = False,
        allow_page_target: bool = False,
    ) -> dict:
        if _context_cancelled(context):
            raise _ActionInterrupted(
                pb.ACTION_TERMINAL_STATE_CANCELLED,
                pb.ACTION_ERROR_CODE_CANCELLED,
                retryable=True,
            )
        if deadline_unix_ms and int(time.time() * 1000) >= deadline_unix_ms:
            raise _ActionInterrupted(
                pb.ACTION_TERMINAL_STATE_TIMEOUT,
                pb.ACTION_ERROR_CODE_DEADLINE_EXCEEDED,
            )
        epoch, _ = self._lease(session, page)
        if expected_epoch and epoch != expected_epoch:
            raise _ActionInterrupted(
                pb.ACTION_TERMINAL_STATE_FAILED,
                pb.ACTION_ERROR_CODE_EPOCH_CHANGED,
            )
        if allow_page_target and not element_ref:
            target = {"documentMarker": session.document_marker(page)}
        else:
            try:
                target = session.inspect_action_target(page, element_ref)
            except SessionNotFoundError:
                target = None
        if target is None:
            raise _ActionInterrupted(
                pb.ACTION_TERMINAL_STATE_FAILED,
                pb.ACTION_ERROR_CODE_STALE_REF,
                retryable=True,
            )
        if expected_document and target.get("documentMarker") != expected_document:
            state = perception._page_epoch_state(session, page)
            state.epoch = max(1, int(state.epoch) + 1)
            state.last_snapshot_id = ""
            raise _ActionInterrupted(
                pb.ACTION_TERMINAL_STATE_FAILED,
                pb.ACTION_ERROR_CODE_EPOCH_CHANGED,
            )
        if allow_page_target and not element_ref:
            return target
        invalid = (
            float(target.get("width", 0) or 0) <= 0
            or float(target.get("height", 0) or 0) <= 0
            or not target.get("visible")
            or (not allow_out_of_view and not target.get("inViewport"))
            or target.get("occluded")
            or target.get("disabled")
            or not target.get("actionable")
        )
        if invalid:
            raise _ActionInterrupted(
                pb.ACTION_TERMINAL_STATE_FAILED,
                pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
                retryable=True,
            )
        if require_focus and not target.get("focused"):
            raise _ActionInterrupted(
                pb.ACTION_TERMINAL_STATE_FAILED,
                pb.ACTION_ERROR_CODE_FOCUS_LOST,
                retryable=True,
            )
        return target

    def _validate_action(
        self,
        session: Session,
        page,
        element,
        intent,
        context,
        outcome,
        *,
        allowed_kinds,
        allow_out_of_view=False,
        allow_page_target=False,
        require_lease=True,
    ):
        if _context_cancelled(context):
            return None, self._reject(
                outcome,
                pb.ACTION_TERMINAL_STATE_CANCELLED,
                pb.ACTION_ERROR_CODE_CANCELLED,
                retryable=True,
            )
        if intent.deadline_unix_ms and int(time.time() * 1000) >= intent.deadline_unix_ms:
            return None, self._reject(
                outcome,
                pb.ACTION_TERMINAL_STATE_TIMEOUT,
                pb.ACTION_ERROR_CODE_DEADLINE_EXCEEDED,
            )
        if intent.kind not in allowed_kinds:
            return None, self._reject(
                outcome,
                pb.ACTION_TERMINAL_STATE_REJECTED,
                pb.ACTION_ERROR_CODE_INVALID_INTENT,
            )

        epoch, snapshot_id = self._lease(session, page)
        outcome.observed_epoch = epoch
        element_epoch = int(element.epoch) if element is not None else 0
        element_snapshot = str(element.snapshot_id) if element is not None else ""
        element_ref = int(element.id) if element is not None else 0
        expected_epoch = int(intent.expected_epoch or element_epoch or epoch)
        outcome.expected_epoch = expected_epoch
        expected_snapshot = intent.expected_snapshot_id or element_snapshot
        if require_lease and (not expected_epoch or not expected_snapshot):
            return None, self._reject(
                outcome,
                pb.ACTION_TERMINAL_STATE_REJECTED,
                pb.ACTION_ERROR_CODE_INVALID_INTENT,
            )
        if expected_epoch and epoch != expected_epoch:
            return None, self._reject(
                outcome,
                pb.ACTION_TERMINAL_STATE_REJECTED,
                pb.ACTION_ERROR_CODE_STALE_REF,
                retryable=True,
            )
        if element_epoch and epoch != element_epoch:
            return None, self._reject(
                outcome,
                pb.ACTION_TERMINAL_STATE_REJECTED,
                pb.ACTION_ERROR_CODE_STALE_REF,
                retryable=True,
            )
        if expected_snapshot and snapshot_id != expected_snapshot:
            return None, self._reject(
                outcome,
                pb.ACTION_TERMINAL_STATE_REJECTED,
                pb.ACTION_ERROR_CODE_STALE_REF,
                retryable=True,
            )

        if allow_page_target and not element_ref:
            return {"documentMarker": session.document_marker(page)}, None

        try:
            target = session.inspect_action_target(page, element_ref)
        except SessionNotFoundError:
            target = None
        if target is None:
            return None, self._reject(
                outcome,
                pb.ACTION_TERMINAL_STATE_REJECTED,
                pb.ACTION_ERROR_CODE_STALE_REF,
                retryable=True,
            )
        invalid = (
            float(target.get("width", 0) or 0) <= 0
            or float(target.get("height", 0) or 0) <= 0
            or not target.get("visible")
            or target.get("occluded")
            or target.get("disabled")
            or not target.get("actionable")
            or (not allow_out_of_view and not target.get("inViewport"))
        )
        if invalid:
            return None, self._reject(
                outcome,
                pb.ACTION_TERMINAL_STATE_REJECTED,
                pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
                retryable=True,
            )
        outcome.stages.append(_stage(pb.ACTION_PHASE_PRECONDITION_VALIDATED))
        return target, None

    @staticmethod
    def _cached_outcome(session: Session, action_id: str):
        payload = session.get_action_outcome(action_id)
        if payload is None:
            return None
        cached = pb.ActionOutcome()
        cached.ParseFromString(payload)
        cached.duplicate = True
        return cached

    @staticmethod
    def _cache_outcome(session: Session, outcome):
        session.put_action_outcome(outcome.action_id, outcome.SerializeToString())

    def _finish_action(
        self, session, page, intent, outcome, context, *, expected_document=""
    ):
        outcome.input_path = _input_path(session)
        if _context_cancelled(context):
            outcome.terminal_state = pb.ACTION_TERMINAL_STATE_CANCELLED
            outcome.error_code = pb.ACTION_ERROR_CODE_CANCELLED
            outcome.retryable = outcome.side_effect_state == pb.SIDE_EFFECT_STATE_NONE
            return outcome
        if intent.deadline_unix_ms and int(time.time() * 1000) >= intent.deadline_unix_ms:
            outcome.terminal_state = pb.ACTION_TERMINAL_STATE_TIMEOUT
            outcome.error_code = pb.ACTION_ERROR_CODE_DEADLINE_EXCEEDED
            outcome.stability_state = pb.ACTION_STABILITY_STATE_TIMEOUT
            return outcome

        outcome.stability_state = pb.ACTION_STABILITY_STATE_WAITING
        timeout_ms = (
            int(intent.wait_policy.timeout_ms)
            if intent.HasField("wait_policy") and intent.wait_policy.timeout_ms
            else 5000
        )
        end = time.monotonic() + max(0.001, timeout_ms / 1000.0)
        deadline_limited = False
        if intent.deadline_unix_ms:
            remaining = max(0.0, intent.deadline_unix_ms / 1000.0 - time.time())
            if time.monotonic() + remaining < end:
                end = time.monotonic() + remaining
                deadline_limited = True
        until = (
            int(intent.wait_policy.until)
            if intent.HasField("wait_policy")
            else pb.WaitPolicy.UNTIL_LOAD
        )
        wanted = (
            {"interactive", "complete"}
            if until == pb.WaitPolicy.UNTIL_DOMCONTENTLOADED
            else {"complete"}
        )
        network_quiet_since = None
        stable = False
        while time.monotonic() < end:
            if _context_cancelled(context):
                outcome.terminal_state = pb.ACTION_TERMINAL_STATE_CANCELLED
                outcome.error_code = pb.ACTION_ERROR_CODE_CANCELLED
                outcome.retryable = False
                return outcome

            epoch, _ = self._lease(session, page)
            if expected_document:
                try:
                    marker = session.document_marker(page)
                except DriverError:
                    marker = ""
                if (
                    marker
                    and marker != expected_document
                    and epoch == outcome.expected_epoch
                ):
                    state = perception._page_epoch_state(session, page)
                    state.epoch = max(1, int(state.epoch) + 1)
                    state.last_snapshot_id = ""
                    epoch = int(state.epoch)
            outcome.observed_epoch = epoch
            if (
                epoch != outcome.expected_epoch
                and outcome.navigation_state
                != pb.ACTION_NAVIGATION_STATE_STARTED
            ):
                outcome.navigation_state = pb.ACTION_NAVIGATION_STATE_STARTED
                outcome.stages.append(_stage(pb.ACTION_PHASE_NAVIGATION_STARTED))

            try:
                ready = session.eval_value(page, "document.readyState")
            except DriverError:
                ready = None
            if ready in wanted:
                if until == pb.WaitPolicy.UNTIL_NETWORKIDLE:
                    network_quiet_since = network_quiet_since or time.monotonic()
                    stable = time.monotonic() - network_quiet_since >= 0.3
                else:
                    stable = True
            else:
                network_quiet_since = None
            if stable:
                break
            time.sleep(min(0.05, max(0.0, end - time.monotonic())))

        if not stable:
            outcome.terminal_state = pb.ACTION_TERMINAL_STATE_TIMEOUT
            outcome.error_code = (
                pb.ACTION_ERROR_CODE_DEADLINE_EXCEEDED
                if deadline_limited
                else pb.ACTION_ERROR_CODE_TIMEOUT
            )
            outcome.stability_state = pb.ACTION_STABILITY_STATE_TIMEOUT
            return outcome
        outcome.stability_state = pb.ACTION_STABILITY_STATE_STABLE
        if outcome.navigation_state == pb.ACTION_NAVIGATION_STATE_STARTED:
            outcome.navigation_state = pb.ACTION_NAVIGATION_STATE_COMPLETED
        outcome.stages.append(_stage(pb.ACTION_PHASE_STABLE))
        if intent.HasField("postcondition") and intent.postcondition.expression:
            outcome.postcondition_state = pb.ACTION_POSTCONDITION_STATE_PENDING
            if not perception.assert_expression(
                session, page, intent.postcondition.expression
            ):
                outcome.postcondition_state = pb.ACTION_POSTCONDITION_STATE_FAILED
                outcome.terminal_state = pb.ACTION_TERMINAL_STATE_FAILED
                outcome.error_code = pb.ACTION_ERROR_CODE_ASSERTION_FAILED
                return outcome
            outcome.postcondition_state = pb.ACTION_POSTCONDITION_STATE_ASSERTED
            outcome.stages.append(_stage(pb.ACTION_PHASE_ASSERTED))
            outcome.terminal_state = pb.ACTION_TERMINAL_STATE_ASSERTED
        else:
            outcome.postcondition_state = pb.ACTION_POSTCONDITION_STATE_NOT_REQUESTED
            outcome.terminal_state = pb.ACTION_TERMINAL_STATE_STABLE
        return outcome

    @staticmethod
    def _candidates(session: Session, page, element_ref: int):
        record = session.elements.get(element_ref)
        if record is None or record.page_id != page.id:
            raise SessionNotFoundError(f"未知或跨页 ElementRef: {element_ref}")
        return record.candidates

    def _prepare_native_select(self, session: Session, page, element_ref: int, select):
        selector = select.WhichOneof("selector")
        if selector not in {"value", "label", "index"}:
            return {"ok": False, "error": "invalid_selector", "events": 0}
        selected = getattr(select, selector)
        payload = {"kind": selector, "selected": selected}
        candidates = self._candidates(session, page, element_ref)
        return session.eval_value(
            page,
            _NATIVE_SELECT_PREPARE_JS
            % (json.dumps(candidates), json.dumps(payload)),
        )

    def _native_select(self, session: Session, page, element_ref: int, prepared):
        candidates = self._candidates(session, page, element_ref)
        payload = {
            "value": str(prepared.get("value", "")),
            "index": int(prepared.get("index", -1)),
        }
        return session.eval_value(
            page,
            _NATIVE_SELECT_COMMIT_JS
            % (json.dumps(candidates), json.dumps(payload)),
        )

    def _scroll_into_view_plan(self, session: Session, page, element_ref: int):
        candidates = self._candidates(session, page, element_ref)
        return session.eval_value(
            page, _SCROLL_INTO_VIEW_PLAN_JS % json.dumps(candidates)
        )

    def _scroll_into_view_step(
        self, session: Session, page, element_ref: int, dx: float, dy: float
    ):
        candidates = self._candidates(session, page, element_ref)
        return session.eval_value(
            page,
            _SCROLL_INTO_VIEW_STEP_JS
            % (json.dumps(candidates), json.dumps(float(dx)), json.dumps(float(dy))),
        )

    def _scroll_metrics(self, session: Session, page, element_ref: int):
        candidates = (
            self._candidates(session, page, element_ref) if element_ref else []
        )
        return session.eval_value(
            page, _SCROLL_METRICS_JS % json.dumps(candidates)
        )

    def _scroll_step(self, session: Session, page, element_ref: int, dx: float, dy: float):
        candidates = (
            self._candidates(session, page, element_ref) if element_ref else []
        )
        return session.eval_value(
            page,
            _SCROLL_STEP_JS
            % (json.dumps(candidates), json.dumps(float(dx)), json.dumps(float(dy))),
        )

    @staticmethod
    def _intent_for(request, default_kind):
        explicit = request.HasField("intent")
        intent = pb.ActionIntent()
        if explicit:
            intent.CopyFrom(request.intent)
        else:
            intent.action_id = f"legacy-{uuid.uuid4().hex}"
            intent.kind = default_kind
        return intent, not explicit

    # -- Capabilities（tasks 3.1）---------------------------------------

    def Capabilities(self, request, context):
        return pb.CapabilitiesResponse(
            caps=pb.Caps(
                js_execution=True,
                supported_tiers=[_TIER_T2],
                fetch=True,
                multimodal_screenshot=True,
                multimodal_ax_tree=True,
                multimodal_dom=True,
                multimodal_coordinates=True,
                # OCR 能力如实声明（design D3）：引擎依赖缺失时为 False，
                # 控制面据此降级采集而非失败。
                multimodal_ocr=ocr_mod.available(),
                multimodal_network=True,
                action_epoch=True,
                semantic_select=True,
                semantic_scroll=True,
                action_outcome=True,
                action_input_paths=[pb.ACTION_INPUT_PATH_CDP_FALLBACK],
            )
        )

    # -- LaunchSession + Warming + SelfCheck 收口（tasks 3.1 / 3.6 / 4.4）

    def LaunchSession(self, request, context):
        identity = request.identity
        profile = identity.profile if identity else ""
        seed = identity.seed if identity else ""
        proxy_url = request.proxy.url if request.HasField("proxy") else None

        try:
            browser = launch_browser(proxy_url=proxy_url)
            browser.wait_ready(timeout=25)
        except ChromeNotFoundError as exc:
            return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, f"启动失败: {exc}")

        session_id = f"cdp-{uuid.uuid4().hex[:12]}"
        # 消费控制面派生的 FingerprintSpec（fingerprint-coherence）：携带时用真实派生
        # 结果（吃 seed、跨面自洽、字节级稳定），否则回退占位画像（向后兼容）。驱动
        # 只注入不派生（控制面单源，I-3）。
        carried_fp = request.HasField("fingerprint")
        if carried_fp:
            fp_profile = fingerprint_mod.profile_from_spec(request.fingerprint)
            geo_mismatch = bool(request.fingerprint.geo.mismatch)
        else:
            fp_profile = fingerprint_mod.profile_for(profile)
            geo_mismatch = False
        session = Session(
            id=session_id,
            browser=browser,
            profile=profile,
            seed=seed,
            tier=int(request.tier),
            fingerprint_profile=fp_profile.as_dict(),
            geo_mismatch=geo_mismatch,
        )
        # Warming：登记一致性指纹注入脚本（top-of-frame），再建默认页应用之。
        session.init_scripts.append(fingerprint_mod.build_injection_script(fp_profile))
        try:
            page = session.create_page(url="about:blank")
        except DriverError as exc:
            browser.close()
            return _abort(context, grpc.StatusCode.INTERNAL, f"Warming 建页失败: {exc}")

        # SelfCheck 收口（4.4）：usable=false 不进入 Ready。
        checker = SelfChecker(session, injected_profile=fp_profile)
        result = checker.run(page)
        session.report_notes = result.notes()
        if not result.usable:
            reasons = "; ".join(p.note() for p in result.failed())
            browser.close()
            return _abort(
                context,
                grpc.StatusCode.FAILED_PRECONDITION,
                f"SelfCheck 未通过，会话拒绝投用: {reasons}",
            )

        session.usable = True
        with self._lock:
            self._sessions[session_id] = session
        return pb.LaunchSessionResponse(session=pb.SessionHandle(id=session_id))

    # -- 导航与感知（tasks 3.2）----------------------------------------

    def Navigate(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, request.page)
            until = int(request.wait_policy.until) if request.HasField("wait_policy") else 1
            timeout_ms = (
                int(request.wait_policy.timeout_ms)
                if request.HasField("wait_policy") and request.wait_policy.timeout_ms
                else 30000
            )
            page = perception.navigate(session, page, request.url, until=until, timeout_ms=timeout_ms)
            self._detect_and_report_challenge(session, page)
            return pb.NavigateResponse(page=pb.PageRef(id=page.id))
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    def Snapshot(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, request.page)
            if page is None:
                return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, "无可用页面")
            channels = list(request.channels)
            regions = [(b.x, b.y, b.width, b.height) for b in request.ocr_regions]
            data = perception.snapshot(session, page, channels=channels, ocr_regions=regions)
            return pb.SnapshotResponse(snapshot=_snapshot_to_proto(data))
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    def Resolve(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, request.page)
            if page is None:
                return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, "无可用页面")
            candidates = [(int(c.modality), c.value) for c in request.locator.candidates]
            ref_id = perception.resolve(session, page, candidates)
            return pb.ResolveResponse(element=pb.ElementRef(id=ref_id))
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    # -- 拟人原语（tasks 3.3 / 3.4）------------------------------------

    def HumanClick(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, request.page)
            if page is None:
                return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, "无可用页面")
            intent, degraded = self._intent_for(
                request, pb.SEMANTIC_ACTION_KIND_CLICK
            )
            outcome = self._new_outcome(
                intent.action_id or f"invalid-{uuid.uuid4().hex}",
                intent.expected_epoch,
                degraded=degraded,
            )
            with session._action_lock:
                if not degraded and intent.action_id:
                    cached = self._cached_outcome(session, intent.action_id)
                    if cached is not None:
                        return pb.HumanClickResponse(outcome=cached)
                if not degraded and not intent.action_id:
                    self._reject(
                        outcome,
                        pb.ACTION_TERMINAL_STATE_REJECTED,
                        pb.ACTION_ERROR_CODE_INVALID_INTENT,
                    )
                    return pb.HumanClickResponse(outcome=outcome)

                target, rejected = self._validate_action(
                    session,
                    page,
                    request.element,
                    intent,
                    context,
                    outcome,
                    allowed_kinds={
                        pb.SEMANTIC_ACTION_KIND_CLICK,
                        pb.SEMANTIC_ACTION_KIND_SELECT,
                    },
                    require_lease=not degraded,
                )
                if rejected is not None:
                    self._cache_outcome(session, outcome)
                    return pb.HumanClickResponse(outcome=outcome)
                expected_document = str(target.get("documentMarker", ""))

                select_input_started = False
                try:
                    if intent.kind == pb.SEMANTIC_ACTION_KIND_SELECT:
                        prepared = self._prepare_native_select(
                            session, page, request.element.id, intent.select
                        )
                        if not isinstance(prepared, dict) or not prepared.get("ok"):
                            self._reject(
                                outcome,
                                pb.ACTION_TERMINAL_STATE_REJECTED,
                                pb.ACTION_ERROR_CODE_INVALID_INTENT,
                            )
                            self._cache_outcome(session, outcome)
                            return pb.HumanClickResponse(outcome=outcome)
                        # focus/commit 都可能产生页面可观察副作用。必须在二者之前
                        # 持久化 input_started；commit 的 CDP 响应若丢失，只能报告
                        # unknown side effect，不能伪造为 none/zero。
                        outcome.stages.append(_stage(pb.ACTION_PHASE_INPUT_STARTED))
                        outcome.input_path = pb.ACTION_INPUT_PATH_CDP_FALLBACK
                        outcome.side_effect_state = pb.SIDE_EFFECT_STATE_UNKNOWN
                        outcome.input_event_count = 1
                        select_input_started = True
                        session.focus_element(page, request.element.id)
                        self._guard_action(
                            session,
                            page,
                            request.element.id,
                            outcome.expected_epoch,
                            intent.deadline_unix_ms,
                            context,
                            require_focus=True,
                            expected_document=expected_document,
                        )
                        selected = self._native_select(
                            session, page, request.element.id, prepared
                        )
                        if not isinstance(selected, dict) or not selected.get("ok"):
                            outcome.terminal_state = pb.ACTION_TERMINAL_STATE_FAILED
                            outcome.error_code = pb.ACTION_ERROR_CODE_INVALID_INTENT
                            outcome.side_effect_state = pb.SIDE_EFFECT_STATE_PARTIAL
                            self._cache_outcome(session, outcome)
                            return pb.HumanClickResponse(outcome=outcome)
                        outcome.selected_value = str(selected.get("value", ""))
                        outcome.select_input_events = int(selected.get("inputEvents", 0))
                        outcome.select_change_events = int(selected.get("changeEvents", 0))
                        outcome.input_event_count = (
                            outcome.select_input_events + outcome.select_change_events
                        )
                        if (
                            outcome.select_input_events != 1
                            or outcome.select_change_events != 1
                            or not selected.get("verified")
                        ):
                            outcome.side_effect_state = pb.SIDE_EFFECT_STATE_PARTIAL
                            outcome.terminal_state = pb.ACTION_TERMINAL_STATE_FAILED
                            outcome.error_code = pb.ACTION_ERROR_CODE_ASSERTION_FAILED
                            self._cache_outcome(session, outcome)
                            return pb.HumanClickResponse(outcome=outcome)
                    else:
                        params = params_from_proto(
                            request.behavior if request.HasField("behavior") else None
                        )
                        guarded = _GuardedSynth(
                            self._synth,
                            lambda **kw: self._guard_action(
                                session,
                                page,
                                request.element.id,
                                outcome.expected_epoch,
                                intent.deadline_unix_ms,
                                context,
                                expected_document=expected_document,
                                **kw,
                            ),
                        )
                        boundary_events = {"count": 0}

                        def click_input_guard():
                            self._guard_action(
                                session,
                                page,
                                request.element.id,
                                outcome.expected_epoch,
                                intent.deadline_unix_ms,
                                context,
                                require_focus=bool(intent.require_focus),
                                expected_document=expected_document,
                            )
                            boundary_events["count"] += 1

                        outcome.stages.append(_stage(pb.ACTION_PHASE_INPUT_STARTED))
                        humanize.human_click(
                            session,
                            page,
                            request.element.id,
                            guarded,
                            params,
                            input_guard=click_input_guard,
                        )
                        outcome.input_event_count = boundary_events["count"]
                    outcome.side_effect_state = pb.SIDE_EFFECT_STATE_COMPLETE
                    outcome.stages.append(_stage(pb.ACTION_PHASE_INPUT_COMPLETED))
                    if intent.kind == pb.SEMANTIC_ACTION_KIND_SELECT:
                        outcome.input_path = pb.ACTION_INPUT_PATH_CDP_FALLBACK
                    self._finish_action(
                        session,
                        page,
                        intent,
                        outcome,
                        context,
                        expected_document=expected_document,
                    )
                    if intent.kind == pb.SEMANTIC_ACTION_KIND_SELECT:
                        outcome.input_path = pb.ACTION_INPUT_PATH_CDP_FALLBACK
                except _ActionInterrupted as exc:
                    if "boundary_events" in locals():
                        outcome.input_event_count = boundary_events["count"]
                    outcome.observed_epoch = self._lease(session, page)[0]
                    outcome.terminal_state = exc.terminal_state
                    outcome.error_code = exc.error_code
                    outcome.retryable = exc.retryable
                    outcome.side_effect_state = (
                        pb.SIDE_EFFECT_STATE_PARTIAL
                        if outcome.input_event_count
                        else pb.SIDE_EFFECT_STATE_NONE
                    )
                except humanize.TargetNotActionableError:
                    if "boundary_events" in locals():
                        outcome.input_event_count = boundary_events["count"]
                    outcome.observed_epoch = self._lease(session, page)[0]
                    outcome.terminal_state = pb.ACTION_TERMINAL_STATE_FAILED
                    outcome.error_code = pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE
                    outcome.retryable = True
                    outcome.side_effect_state = (
                        pb.SIDE_EFFECT_STATE_PARTIAL
                        if outcome.input_event_count
                        else pb.SIDE_EFFECT_STATE_NONE
                    )
                except DriverError:
                    if "boundary_events" in locals():
                        outcome.input_event_count = boundary_events["count"]
                    outcome.observed_epoch = self._lease(session, page)[0]
                    outcome.terminal_state = pb.ACTION_TERMINAL_STATE_FAILED
                    outcome.error_code = pb.ACTION_ERROR_CODE_UNKNOWN
                    if select_input_started:
                        outcome.input_path = pb.ACTION_INPUT_PATH_CDP_FALLBACK
                        outcome.input_event_count = max(1, outcome.input_event_count)
                        outcome.side_effect_state = pb.SIDE_EFFECT_STATE_UNKNOWN
                    else:
                        outcome.side_effect_state = (
                            pb.SIDE_EFFECT_STATE_PARTIAL
                            if outcome.input_event_count
                            else pb.SIDE_EFFECT_STATE_NONE
                        )
                self._cache_outcome(session, outcome)
                return pb.HumanClickResponse(outcome=outcome)
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    def HumanType(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, request.page)
            if page is None:
                return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, "无可用页面")
            intent, degraded = self._intent_for(request, pb.SEMANTIC_ACTION_KIND_TYPE)
            outcome = self._new_outcome(
                intent.action_id or f"invalid-{uuid.uuid4().hex}",
                intent.expected_epoch,
                degraded=degraded,
            )
            with session._action_lock:
                if not degraded and intent.action_id:
                    cached = self._cached_outcome(session, intent.action_id)
                    if cached is not None:
                        return pb.HumanTypeResponse(outcome=cached)
                if not degraded and not intent.action_id:
                    self._reject(
                        outcome,
                        pb.ACTION_TERMINAL_STATE_REJECTED,
                        pb.ACTION_ERROR_CODE_INVALID_INTENT,
                    )
                    return pb.HumanTypeResponse(outcome=outcome)
                target, rejected = self._validate_action(
                    session,
                    page,
                    request.element,
                    intent,
                    context,
                    outcome,
                    allowed_kinds={pb.SEMANTIC_ACTION_KIND_TYPE},
                    require_lease=not degraded,
                )
                if rejected is not None:
                    self._cache_outcome(session, outcome)
                    return pb.HumanTypeResponse(outcome=outcome)
                expected_document = str(target.get("documentMarker", ""))

                # focus() 本身不是用户输入；在第一个按键前重新探测 activeElement。
                session.focus_element(page, request.element.id)
                try:
                    self._guard_action(
                        session,
                        page,
                        request.element.id,
                        outcome.expected_epoch,
                        intent.deadline_unix_ms,
                        context,
                        require_focus=True,
                        expected_document=expected_document,
                    )
                    params = params_from_proto(
                        request.behavior if request.HasField("behavior") else None
                    )
                    which = request.WhichOneof("text_source")
                    if which == "secret_ref":
                        text, is_secret = request.secret_ref, True
                    else:
                        text, is_secret = request.text, False
                    guarded = _GuardedSynth(
                        self._synth,
                        lambda **kw: self._guard_action(
                            session,
                            page,
                            request.element.id,
                            outcome.expected_epoch,
                            intent.deadline_unix_ms,
                            context,
                            expected_document=expected_document,
                            **kw,
                        ),
                    )
                    boundary_events = {"count": 0}

                    def type_input_guard():
                        self._guard_action(
                            session,
                            page,
                            request.element.id,
                            outcome.expected_epoch,
                            intent.deadline_unix_ms,
                            context,
                            require_focus=True,
                            expected_document=expected_document,
                        )
                        boundary_events["count"] += 1

                    outcome.stages.append(_stage(pb.ACTION_PHASE_INPUT_STARTED))
                    humanize.human_type(
                        session,
                        page,
                        request.element.id,
                        text,
                        is_secret,
                        self._resolver,
                        guarded,
                        params,
                        input_guard=type_input_guard,
                    )
                    outcome.characters_input = boundary_events["count"]
                    outcome.input_event_count = boundary_events["count"]
                    outcome.side_effect_state = pb.SIDE_EFFECT_STATE_COMPLETE
                    outcome.stages.append(_stage(pb.ACTION_PHASE_INPUT_COMPLETED))
                    self._finish_action(
                        session,
                        page,
                        intent,
                        outcome,
                        context,
                        expected_document=expected_document,
                    )
                except _ActionInterrupted as exc:
                    if "boundary_events" in locals():
                        outcome.characters_input = boundary_events["count"]
                        outcome.input_event_count = boundary_events["count"]
                    outcome.observed_epoch = self._lease(session, page)[0]
                    outcome.terminal_state = exc.terminal_state
                    outcome.error_code = exc.error_code
                    outcome.retryable = exc.retryable
                    outcome.side_effect_state = (
                        pb.SIDE_EFFECT_STATE_PARTIAL
                        if outcome.input_event_count
                        else pb.SIDE_EFFECT_STATE_NONE
                    )
                except humanize.TargetNotActionableError:
                    if "boundary_events" in locals():
                        outcome.characters_input = boundary_events["count"]
                        outcome.input_event_count = boundary_events["count"]
                    outcome.observed_epoch = self._lease(session, page)[0]
                    outcome.terminal_state = pb.ACTION_TERMINAL_STATE_FAILED
                    outcome.error_code = pb.ACTION_ERROR_CODE_FOCUS_LOST
                    outcome.retryable = True
                    outcome.side_effect_state = (
                        pb.SIDE_EFFECT_STATE_PARTIAL
                        if outcome.input_event_count
                        else pb.SIDE_EFFECT_STATE_NONE
                    )
                except DriverError:
                    if "boundary_events" in locals():
                        outcome.characters_input = boundary_events["count"]
                        outcome.input_event_count = boundary_events["count"]
                    outcome.observed_epoch = self._lease(session, page)[0]
                    outcome.terminal_state = pb.ACTION_TERMINAL_STATE_FAILED
                    outcome.error_code = pb.ACTION_ERROR_CODE_UNKNOWN
                    outcome.side_effect_state = (
                        pb.SIDE_EFFECT_STATE_PARTIAL
                        if outcome.input_event_count
                        else pb.SIDE_EFFECT_STATE_NONE
                    )
                self._cache_outcome(session, outcome)
                return pb.HumanTypeResponse(outcome=outcome)
        except KeyError as exc:
            # secretRef 解析失败：不静默降级，明确报错供换身份/人工。
            return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, f"secretRef 解析失败: {exc}")
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    def HumanScroll(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, request.page)
            if page is None:
                return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, "无可用页面")
            intent, degraded = self._intent_for(request, pb.SEMANTIC_ACTION_KIND_SCROLL)
            outcome = self._new_outcome(
                intent.action_id or f"invalid-{uuid.uuid4().hex}",
                intent.expected_epoch,
                degraded=degraded,
            )
            with session._action_lock:
                if not degraded and intent.action_id:
                    cached = self._cached_outcome(session, intent.action_id)
                    if cached is not None:
                        return pb.HumanScrollResponse(outcome=cached)
                if not degraded and not intent.action_id:
                    self._reject(
                        outcome,
                        pb.ACTION_TERMINAL_STATE_REJECTED,
                        pb.ACTION_ERROR_CODE_INVALID_INTENT,
                    )
                    return pb.HumanScrollResponse(outcome=outcome)

                scroll = intent.scroll
                container_ref = int(scroll.container.id)
                into_view_ref = int(scroll.scroll_into_view_target.id)
                target_ref = container_ref or int(request.target.id) or into_view_ref
                page_target = target_ref == 0
                allow_out = bool(
                    into_view_ref and into_view_ref == target_ref
                )
                target, rejected = self._validate_action(
                    session,
                    page,
                    pb.ElementRef(
                        id=target_ref,
                        snapshot_id=request.target.snapshot_id,
                        epoch=request.target.epoch,
                    ),
                    intent,
                    context,
                    outcome,
                    allowed_kinds={pb.SEMANTIC_ACTION_KIND_SCROLL},
                    allow_out_of_view=allow_out,
                    allow_page_target=page_target,
                    require_lease=not degraded,
                )
                if rejected is not None:
                    self._cache_outcome(session, outcome)
                    return pb.HumanScrollResponse(outcome=outcome)
                expected_document = str(target.get("documentMarker", ""))
                try:
                    if degraded:
                        params = params_from_proto(
                            request.behavior if request.HasField("behavior") else None
                        )
                        boundary_events = {"count": 0}

                        def scroll_input_guard():
                            self._guard_action(
                                session,
                                page,
                                request.target.id,
                                outcome.expected_epoch,
                                intent.deadline_unix_ms,
                                context,
                                require_focus=False,
                                expected_document=expected_document,
                                allow_page_target=page_target,
                            )
                            boundary_events["count"] += 1

                        outcome.stages.append(_stage(pb.ACTION_PHASE_INPUT_STARTED))
                        humanize.human_scroll(
                            session,
                            page,
                            request.target.id,
                            self._synth,
                            params,
                            input_guard=scroll_input_guard,
                        )
                        outcome.input_event_count = boundary_events["count"]
                        outcome.side_effect_state = pb.SIDE_EFFECT_STATE_COMPLETE
                        outcome.stages.append(_stage(pb.ACTION_PHASE_INPUT_COMPLETED))
                        self._finish_action(
                            session,
                            page,
                            intent,
                            outcome,
                            context,
                            expected_document=expected_document,
                        )
                        self._cache_outcome(session, outcome)
                        return pb.HumanScrollResponse(outcome=outcome)

                    direction_present = scroll.direction != pb.SCROLL_DIRECTION_UNKNOWN
                    distance_present = bool(scroll.distance)
                    unit_present = scroll.unit != pb.SCROLL_UNIT_UNKNOWN
                    triple_present = direction_present or distance_present or unit_present
                    triple_valid = (
                        scroll.direction in {
                            pb.SCROLL_DIRECTION_UP,
                            pb.SCROLL_DIRECTION_DOWN,
                            pb.SCROLL_DIRECTION_LEFT,
                            pb.SCROLL_DIRECTION_RIGHT,
                        }
                        and scroll.unit in {
                            pb.SCROLL_UNIT_CSS_PIXEL,
                            pb.SCROLL_UNIT_VIEWPORT,
                            pb.SCROLL_UNIT_PAGE,
                        }
                        and math.isfinite(scroll.distance)
                        and scroll.distance > 0
                    )
                    # 允许纯 scroll_into_view；direction/distance/unit 只要出现任一个，
                    # 就必须作为完整三元组出现，避免猜测缺省方向或单位。
                    if (triple_present and not triple_valid) or (
                        not triple_present and not into_view_ref
                    ):
                        self._reject(
                            outcome,
                            pb.ACTION_TERMINAL_STATE_REJECTED,
                            pb.ACTION_ERROR_CODE_INVALID_INTENT,
                        )
                        self._cache_outcome(session, outcome)
                        return pb.HumanScrollResponse(outcome=outcome)
                    before = self._scroll_metrics(session, page, container_ref)
                    if not isinstance(before, dict) or not before.get("ok"):
                        raise _ActionInterrupted(
                            pb.ACTION_TERMINAL_STATE_FAILED,
                            pb.ACTION_ERROR_CODE_STALE_REF,
                            retryable=True,
                        )
                    params = params_from_proto(
                        request.behavior if request.HasField("behavior") else None
                    )
                    input_started = False
                    if into_view_ref:
                        for _round in range(8):
                            plan = self._scroll_into_view_plan(
                                session, page, into_view_ref
                            )
                            if not isinstance(plan, dict) or not plan.get("ok"):
                                raise _ActionInterrupted(
                                    pb.ACTION_TERMINAL_STATE_FAILED,
                                    pb.ACTION_ERROR_CODE_STALE_REF,
                                    retryable=True,
                                )
                            if plan.get("inViewport"):
                                break
                            plan_dx = float(plan.get("dx", 0.0))
                            plan_dy = float(plan.get("dy", 0.0))
                            horizontal_plan = abs(plan_dx) > abs(plan_dy)
                            total = plan_dx if horizontal_plan else plan_dy
                            if not math.isfinite(total) or total == 0:
                                raise _ActionInterrupted(
                                    pb.ACTION_TERMINAL_STATE_FAILED,
                                    pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
                                    retryable=True,
                                )
                            for sample in self._synth.sample_scroll(total, params):
                                delta = float(sample.dy)
                                self._guard_action(
                                    session,
                                    page,
                                    into_view_ref,
                                    outcome.expected_epoch,
                                    intent.deadline_unix_ms,
                                    context,
                                    require_focus=False,
                                    expected_document=expected_document,
                                    allow_out_of_view=True,
                                )
                                if delta:
                                    if not input_started:
                                        outcome.stages.append(
                                            _stage(pb.ACTION_PHASE_INPUT_STARTED)
                                        )
                                        input_started = True
                                    # Runtime.evaluate 返回前无法知道浏览器是否已完成
                                    # 该片段；先记入 attempt 并标 unknown，成功响应后
                                    # 才收窄为 partial。
                                    outcome.input_event_count += 1
                                    outcome.input_path = pb.ACTION_INPUT_PATH_CDP_FALLBACK
                                    outcome.side_effect_state = pb.SIDE_EFFECT_STATE_UNKNOWN
                                    moved = self._scroll_into_view_step(
                                        session,
                                        page,
                                        into_view_ref,
                                        delta if horizontal_plan else 0.0,
                                        0.0 if horizontal_plan else delta,
                                    )
                                    if not isinstance(moved, dict) or not moved.get("ok"):
                                        raise _ActionInterrupted(
                                            pb.ACTION_TERMINAL_STATE_FAILED,
                                            pb.ACTION_ERROR_CODE_STALE_REF,
                                            retryable=True,
                                        )
                                    outcome.side_effect_state = pb.SIDE_EFFECT_STATE_PARTIAL
                                time.sleep(
                                    max(0.0, float(sample.dt_ms)) / 1000.0
                                )
                        else:
                            raise _ActionInterrupted(
                                pb.ACTION_TERMINAL_STATE_FAILED,
                                pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
                                retryable=True,
                            )
                        self._guard_action(
                            session,
                            page,
                            into_view_ref,
                            outcome.expected_epoch,
                            intent.deadline_unix_ms,
                            context,
                            require_focus=False,
                            expected_document=expected_document,
                        )
                    after = before
                    if triple_valid:
                        distance = float(scroll.distance)
                        horizontal = scroll.direction in {
                            pb.SCROLL_DIRECTION_LEFT,
                            pb.SCROLL_DIRECTION_RIGHT,
                        }
                        if scroll.unit == pb.SCROLL_UNIT_VIEWPORT:
                            distance *= float(
                                before.get("viewportWidth" if horizontal else "viewportHeight", 0)
                            )
                        elif scroll.unit == pb.SCROLL_UNIT_PAGE:
                            distance *= float(
                                before.get("pageWidth" if horizontal else "pageHeight", 0)
                            )
                        sign = -1.0 if scroll.direction in {
                            pb.SCROLL_DIRECTION_UP,
                            pb.SCROLL_DIRECTION_LEFT,
                        } else 1.0
                        total = sign * distance
                        samples = self._synth.sample_scroll(total, params)
                        for sample in samples:
                            self._guard_action(
                                session,
                                page,
                                target_ref,
                                outcome.expected_epoch,
                                intent.deadline_unix_ms,
                                context,
                                require_focus=False,
                                expected_document=expected_document,
                                allow_page_target=page_target,
                            )
                            delta = float(sample.dy)
                            # reading_intent=false 时不注入 sampler 的阅读停顿；运动
                            # 片段仍保留其人类量级时延。
                            if delta or scroll.reading_intent:
                                if delta:
                                    if not input_started:
                                        outcome.stages.append(
                                            _stage(pb.ACTION_PHASE_INPUT_STARTED)
                                        )
                                        input_started = True
                                    outcome.input_event_count += 1
                                    outcome.input_path = pb.ACTION_INPUT_PATH_CDP_FALLBACK
                                    outcome.side_effect_state = pb.SIDE_EFFECT_STATE_UNKNOWN
                                    after = self._scroll_step(
                                        session,
                                        page,
                                        container_ref,
                                        delta if horizontal else 0.0,
                                        0.0 if horizontal else delta,
                                    )
                                    if not isinstance(after, dict) or not after.get("ok"):
                                        raise _ActionInterrupted(
                                            pb.ACTION_TERMINAL_STATE_FAILED,
                                            pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
                                            retryable=True,
                                        )
                                    outcome.side_effect_state = pb.SIDE_EFFECT_STATE_PARTIAL
                                time.sleep(max(0.0, float(sample.dt_ms)) / 1000.0)
                    # scrollIntoView 可能改变了根或嵌套容器；末次测量统一作为
                    # actual delta/position 真理源。
                    after = self._scroll_metrics(session, page, container_ref)
                    if not isinstance(after, dict) or not after.get("ok"):
                        raise _ActionInterrupted(
                            pb.ACTION_TERMINAL_STATE_FAILED,
                            pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE,
                        )
                    outcome.actual_scroll_delta_x = float(after.get("x", 0)) - float(
                        before.get("x", 0)
                    )
                    outcome.actual_scroll_delta_y = float(after.get("y", 0)) - float(
                        before.get("y", 0)
                    )
                    outcome.actual_scroll_position_x = float(after.get("x", 0))
                    outcome.actual_scroll_position_y = float(after.get("y", 0))
                    if container_ref:
                        outcome.actual_scroll_container.id = container_ref
                    outcome.input_path = pb.ACTION_INPUT_PATH_CDP_FALLBACK
                    outcome.side_effect_state = (
                        pb.SIDE_EFFECT_STATE_COMPLETE
                        if outcome.input_event_count
                        else pb.SIDE_EFFECT_STATE_NONE
                    )
                    if input_started:
                        outcome.stages.append(_stage(pb.ACTION_PHASE_INPUT_COMPLETED))
                    self._finish_action(
                        session,
                        page,
                        intent,
                        outcome,
                        context,
                        expected_document=expected_document,
                    )
                    # Controlled Runtime.evaluate 是 CDP fallback；覆盖 finish 中 session
                    # 最近一次 click/type 的旧标记。
                    outcome.input_path = pb.ACTION_INPUT_PATH_CDP_FALLBACK
                except _ActionInterrupted as exc:
                    if "boundary_events" in locals():
                        outcome.input_event_count = boundary_events["count"]
                    outcome.observed_epoch = self._lease(session, page)[0]
                    outcome.terminal_state = exc.terminal_state
                    outcome.error_code = exc.error_code
                    outcome.retryable = exc.retryable
                    outcome.side_effect_state = (
                        pb.SIDE_EFFECT_STATE_PARTIAL
                        if outcome.input_event_count
                        else pb.SIDE_EFFECT_STATE_NONE
                    )
                except humanize.TargetNotActionableError:
                    if "boundary_events" in locals():
                        outcome.input_event_count = boundary_events["count"]
                    outcome.observed_epoch = self._lease(session, page)[0]
                    outcome.terminal_state = pb.ACTION_TERMINAL_STATE_FAILED
                    outcome.error_code = pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE
                    outcome.retryable = True
                    outcome.side_effect_state = (
                        pb.SIDE_EFFECT_STATE_PARTIAL
                        if outcome.input_event_count
                        else pb.SIDE_EFFECT_STATE_NONE
                    )
                except DriverError:
                    if "boundary_events" in locals():
                        outcome.input_event_count = boundary_events["count"]
                    outcome.observed_epoch = self._lease(session, page)[0]
                    outcome.terminal_state = pb.ACTION_TERMINAL_STATE_FAILED
                    outcome.error_code = pb.ACTION_ERROR_CODE_UNKNOWN
                    outcome.side_effect_state = (
                        pb.SIDE_EFFECT_STATE_UNKNOWN
                        if outcome.input_event_count
                        else pb.SIDE_EFFECT_STATE_NONE
                    )
                self._cache_outcome(session, outcome)
                return pb.HumanScrollResponse(outcome=outcome)
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    # -- Extract / Fetch / Assert / SaveState（tasks 3.2 / 3.5）--------

    def Extract(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, request.page)
            if page is None:
                return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, "无可用页面")
            result = perception.extract(
                session,
                page,
                request.schema,
                snapshot_id=request.snapshot_id,
                epoch=request.epoch,
            )
            return _extraction_to_proto(result)
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    def Fetch(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, None)
            if page is None:
                return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, "Fetch 需要活动页面")
            which = request.WhichOneof("body_source")
            if which == "body_secret_ref":
                if not is_secret_ref(request.body_secret_ref):
                    return _abort(context, grpc.StatusCode.INVALID_ARGUMENT, "非法 body_secret_ref")
                body = self._resolver.resolve(request.body_secret_ref).encode("utf-8")
            elif which == "body":
                body = request.body
            else:
                body = None
            result = perception.fetch_via_page(
                session, page, request.url, request.method, dict(request.headers), body,
            )
            return pb.FetchResponse(status=result.status, headers=result.headers, body=result.body)
        except KeyError as exc:
            return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, f"secretRef 解析失败: {exc}")
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    def Assert(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, request.page)
            if page is None:
                return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, "无可用页面")
            ok = perception.assert_expression(session, page, request.assertion.expression)
            return pb.AssertResponse(ok=ok)
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    def SaveState(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, None)
            state_path = perception.save_state(session, page)
            return pb.SaveStateResponse(state_path=state_path)
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    # -- SelfCheck（capability stealth-selfcheck）----------------------

    def SelfCheck(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, None)
            if page is None:
                return _abort(context, grpc.StatusCode.FAILED_PRECONDITION, "无可用页面")
            # 复用 Warming 期选定的同一画像（携带派生指纹或占位），不重新猜测——
            # 保证注入与自检核对同源（fingerprint-coherence 消费契约）。
            if session.fingerprint_profile:
                fp = fingerprint_mod.FingerprintProfile.from_dict(session.fingerprint_profile)
            else:
                fp = fingerprint_mod.profile_for(session.profile)
            result = SelfChecker(session, injected_profile=fp).run(page)
            session.usable = result.usable
            session.report_notes = result.notes()
            # geo_consistent：控制面派生已标注画像地理与出口是否不可调和（geo_mismatch）；
            # 交 Go 自检门以 GeoMismatch 拒启（复用既有 RejectReason，不新增拒启原因）。
            return pb.SelfCheckResponse(
                report=pb.CoherenceReport(
                    coherent=result.coherent(),
                    webdriver_trace=result.webdriver_trace(),
                    headless_trace=result.headless_trace(),
                    geo_consistent=not session.geo_mismatch,
                    notes=result.notes(),
                )
            )
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    def CloseSession(self, request, context):
        try:
            session = self._get_session(request.session.id)
        except SessionNotFoundError:
            return pb.CloseSessionResponse()  # 幂等：未知会话视为已关闭
        with self._lock:
            self._sessions.pop(session.id, None)
        session.close()
        return pb.CloseSessionResponse()

    # -- 硬挑战升级人工（tasks 5.1）------------------------------------

    def _detect_and_report_challenge(self, session: Session, page) -> None:
        signals = escalation_mod.detect_challenge(session, page)
        for sig in signals:
            kind = escalation_mod.classify(sig)
            event = escalation_mod.EscalationEvent(
                kind=kind,
                session_id=session.id,
                reason=f"检测到硬挑战信号: {sig}",
                known_limitation=False,
            )
            session.escalations.append({"kind": kind.value, "signal": sig})
            self._reporter.report(event)

    # -- 生命周期收尾：关闭全部会话（tasks 2.3 / 7.8）------------------

    def shutdown(self) -> None:
        with self._lock:
            sessions = list(self._sessions.values())
            self._sessions.clear()
        for sess in sessions:
            try:
                sess.close()
            except Exception:
                pass


def serve(uds_path: str, *, max_workers: int = 8, escalation_hook=None):
    """在指定 UDS 路径启动 BrowserNode gRPC server，返回 (server, service)。"""
    if os.path.exists(uds_path):
        os.unlink(uds_path)
    parent = os.path.dirname(os.path.abspath(uds_path))
    os.makedirs(parent, exist_ok=True)

    service = BrowserNodeService(escalation_hook=escalation_hook)
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=max_workers))
    pb_grpc.add_BrowserNodeServicer_to_server(service, server)
    server.add_insecure_port(f"unix:{uds_path}")
    server.start()
    _LOG.info("driver-cdp gRPC server listening on unix:%s", uds_path)
    return server, service


def run(uds_path: str) -> None:
    """阻塞式运行：SIGTERM/SIGINT 时优雅关闭并连带清理 Chrome（tasks 2.3）。"""
    server, service = serve(uds_path)
    stop_event = threading.Event()

    def _handle_signal(signum, _frame):
        _LOG.info("driver-cdp received signal %s, shutting down", signum)
        stop_event.set()

    signal.signal(signal.SIGTERM, _handle_signal)
    signal.signal(signal.SIGINT, _handle_signal)

    try:
        stop_event.wait()
    finally:
        service.shutdown()
        server.stop(grace=5).wait()
        if os.path.exists(uds_path):
            try:
                os.unlink(uds_path)
            except OSError:
                pass
