"""BrowserNode gRPC server（driver-cdp T2）。

作为受控子进程经 gRPC over UDS 挂到 Go 控制面（对应 spec "受控子进程" 与 tasks 2.3）。
方法实现委派到 perception/humanize/selfcheck 等模块；本文件负责装配、生命周期、
Warming→SelfCheck→Ready 收口（tasks 3.1 / 4.4）与把内部错误映射为 gRPC status
（不泄漏 traceback/明文）。
"""

from __future__ import annotations

import logging
import os
import signal
import threading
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
            params = params_from_proto(request.behavior if request.HasField("behavior") else None)
            humanize.human_click(session, page, request.element.id, self._synth, params)
            return pb.HumanClickResponse()
        except SessionNotFoundError as exc:
            return _abort(context, grpc.StatusCode.NOT_FOUND, str(exc))
        except DriverError as exc:
            return _abort(context, grpc.StatusCode.INTERNAL, str(exc))

    def HumanType(self, request, context):
        try:
            session = self._get_session(request.session.id)
            page = self._resolve_page(session, request.page)
            params = params_from_proto(request.behavior if request.HasField("behavior") else None)
            which = request.WhichOneof("text_source")
            if which == "secret_ref":
                text, is_secret = request.secret_ref, True
            else:
                text, is_secret = request.text, False
            humanize.human_type(
                session, page, request.element.id, text, is_secret,
                self._resolver, self._synth, params,
            )
            return pb.HumanTypeResponse()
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
            params = params_from_proto(request.behavior if request.HasField("behavior") else None)
            humanize.human_scroll(session, page, request.target.id, self._synth, params)
            return pb.HumanScrollResponse()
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
