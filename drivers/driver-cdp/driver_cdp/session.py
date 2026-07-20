"""会话状态模型（跨模块共享 seam，主 agent 冻结；tasks 6.1）。

server / perception / behavior / selfcheck 都经本模块与一个会话交互，避免各切片
各自持有 CDP 细节而漂移。核心约束固化于此：
- 脚本执行走"attach flatten 会话的默认上下文 + Runtime.evaluate"，**从不** Runtime.enable
  （见 cdp._FORBIDDEN_METHODS 与 spec："不调用 Runtime.enable"）；
- target 挂载用 Target.attachToTarget(flatten=True)，**不**用 Target.setAutoAttach
  （后者的握手形状同属第③层信号）。
"""

from __future__ import annotations

import json
import threading
import time
from collections import OrderedDict
from dataclasses import dataclass, field
from typing import Optional

from .browser import Browser
from .cdp import CDPConnection
from .errors import CDPError, SessionNotFoundError


@dataclass
class ElementRecord:
    """一个 Resolve 产生的稳定元素句柄。

    绑定采用"延迟/可重解析"策略：记录定位器束，动作期按束重新定位当前 box，
    契合蓝图 AX-tree ref 语义（稳定整型 ref，不手写选择器）。
    """

    ref_id: int
    candidates: list[tuple[int, str]]  # [(modality_enum_value, value)]
    page_id: str


@dataclass
class Page:
    """页面/标签页：契约 PageRef.id 即 CDP targetId。"""

    id: str
    cdp_session_id: str


@dataclass
class Session:
    """一个 Chrome 会话的全部驱动侧状态。"""

    id: str
    browser: Browser
    profile: str
    seed: str
    tier: int
    fingerprint_profile: dict = field(default_factory=dict)
    # 携带的控制面派生指纹标注画像固定地理与出口不可调和（fingerprint-coherence
    # geo.mismatch）；SelfCheck 据此置 geo_consistent=false，交自检门以 GeoMismatch 拒启。
    geo_mismatch: bool = False
    # Warming 阶段登记的 top-of-frame 注入脚本；每个新页面 attach 后、导航前应用，
    # 保证指纹脚本在任何页面脚本之前生效（守 spec "指纹脚本在页面脚本前注入"）。
    init_scripts: list[str] = field(default_factory=list)
    pages: dict[str, Page] = field(default_factory=dict)
    default_page_id: Optional[str] = None
    elements: dict[int, ElementRecord] = field(default_factory=dict)
    usable: bool = False
    report_notes: list[str] = field(default_factory=list)
    escalations: list[dict] = field(default_factory=list)
    # 指针当前位置：拟人轨迹从上一落点起始，跨动作连续（更像真人）。
    last_pointer: tuple[float, float] = (0.0, 0.0)
    # 非幂等输入以 session-scoped action_id 去重。缓存保存序列化后的
    # ActionOutcome，既避免 protobuf 可变对象被调用方修改，也限制驻留规模。
    action_outcomes: OrderedDict[str, bytes] = field(default_factory=OrderedDict)
    action_cache_limit: int = 256
    _next_element_id: int = 0
    _lock: threading.Lock = field(default_factory=threading.Lock)
    _action_lock: threading.RLock = field(default_factory=threading.RLock)

    @property
    def conn(self) -> CDPConnection:
        return self.browser.connection

    # -- 页面管理 ---------------------------------------------------------

    def create_page(self, url: str = "about:blank") -> Page:
        """新建标签页并以 flatten 方式 attach，返回 Page。

        不启用任何 domain（尤其不 Runtime.enable）；脚本执行走默认上下文。
        """
        created = self.conn.send("Target.createTarget", {"url": url})
        target_id = created["targetId"]
        attached = self.conn.send(
            "Target.attachToTarget", {"targetId": target_id, "flatten": True}
        )
        page = Page(id=target_id, cdp_session_id=attached["sessionId"])
        # top-of-frame 注入：attach 后、任何真实导航前登记 init 脚本。
        for source in self.init_scripts:
            self.add_init_script(page, source)
        with self._lock:
            self.pages[page.id] = page
            if self.default_page_id is None:
                self.default_page_id = page.id
        return page

    def get_page(self, page_id: Optional[str]) -> Page:
        """按 id 取页面；page_id 为空时返回默认页面（契约多处不带 Page）。"""
        with self._lock:
            if page_id:
                page = self.pages.get(page_id)
                if page is None:
                    raise SessionNotFoundError(f"未知 page: {page_id}")
                return page
            if self.default_page_id is None:
                raise SessionNotFoundError("会话尚无默认页面")
            return self.pages[self.default_page_id]

    # -- 脚本执行（无 Runtime.enable）------------------------------------

    def evaluate(
        self,
        page: Page,
        expression: str,
        *,
        return_by_value: bool = True,
        await_promise: bool = False,
        timeout: float = 30.0,
    ) -> dict:
        """在页面默认上下文求值，返回 CDP Runtime.evaluate 的 result 对象。

        走 attach 会话的默认执行上下文，不调用 Runtime.enable（守传输不变量）。
        """
        params = {
            "expression": expression,
            "returnByValue": return_by_value,
            "awaitPromise": await_promise,
        }
        res = self.conn.send(
            "Runtime.evaluate", params, session_id=page.cdp_session_id, timeout=timeout
        )
        if res.get("exceptionDetails"):
            detail = res["exceptionDetails"]
            raise CDPError(f"Runtime.evaluate 异常: {detail.get('text')}")
        return res.get("result", {})

    def eval_value(self, page: Page, expression: str, **kw):
        """求值并直接返回 JS 值（returnByValue）。"""
        return self.evaluate(page, expression, **kw).get("value")

    def add_init_script(self, page: Page, source: str) -> str:
        """在 top-of-frame、页面脚本前注入脚本（addScriptToEvaluateOnNewDocument）。

        返回注入脚本 identifier。用于一致性指纹注入（tasks 3.6）。
        """
        res = self.conn.send(
            "Page.addScriptToEvaluateOnNewDocument",
            {"source": source, "runImmediately": True},
            session_id=page.cdp_session_id,
        )
        return res.get("identifier", "")

    # -- 元素定位（Resolve / Human* 共享）-------------------------------

    def register_element(self, candidates: list[tuple[int, str]], page_id: str) -> int:
        """登记一个定位器束，分配稳定 ElementRef id。"""
        with self._lock:
            self._next_element_id += 1
            ref_id = self._next_element_id
            self.elements[ref_id] = ElementRecord(
                ref_id=ref_id, candidates=candidates, page_id=page_id
            )
        return ref_id

    def locate_box(self, page: Page, candidates: list[tuple[int, str]]) -> Optional[dict]:
        """按韧性顺序尝试候选，返回首个命中元素的 CSS 像素包围盒；无命中返回 None。

        故意保留 None 作为“全部候选未命中”的内部信号；动作入口必须把它映射为
        零输入 rejection，禁止用 viewport/history 坐标替代。
        """
        payload = json.dumps(candidates)
        expr = _LOCATE_JS % payload
        value = self.eval_value(page, expr)
        if not value:
            return None
        return value

    def element_center(self, element_ref: int) -> Optional[tuple[float, float]]:
        """重解析元素当前中心点（CSS 像素）。找不到返回 None。"""
        record = self.elements.get(element_ref)
        if record is None:
            raise SessionNotFoundError(f"未知 ElementRef: {element_ref}")
        page = self.get_page(record.page_id)
        box = self.locate_box(page, record.candidates)
        if not box:
            return None
        return (box["x"] + box["width"] / 2.0, box["y"] + box["height"] / 2.0)

    def focus_element(self, page: Page, element_ref: int) -> None:
        """聚焦元素以承接键入；重解析失败时静默（保底由调用方处理）。

        用定位器束的候选表达在页面内 focus()，避免依赖 DOM.focus（需节点 id）。
        """
        record = self.elements.get(element_ref)
        if record is None:
            raise SessionNotFoundError(f"未知 ElementRef: {element_ref}")
        payload = json.dumps(record.candidates)
        expr = _FOCUS_JS % payload
        self.eval_value(page, expr)

    def inspect_action_target(self, page: Page, element_ref: int) -> Optional[dict]:
        """输入前重解析 ref 并返回可执行性与焦点状态；未命中返回 None。

        这里故意不提供 viewport/history 坐标 fallback。所有输入动作只能消费这次
        解析得到、仍属于当前 page 的 bbox。
        """
        record = self.elements.get(element_ref)
        if record is None:
            raise SessionNotFoundError(f"未知 ElementRef: {element_ref}")
        if record.page_id != page.id:
            raise SessionNotFoundError(
                f"ElementRef {element_ref} 不属于 page {page.id}"
            )
        payload = json.dumps(record.candidates)
        value = self.eval_value(page, _ACTION_TARGET_JS % payload)
        return value if isinstance(value, dict) and value.get("found") else None

    def document_marker(self, page: Page) -> str:
        """返回动作租约用的当前 document 标记（完整导航或 URL 变化都会变化）。"""
        value = self.eval_value(
            page,
            "String(location.href) + '\\u0000' + String(performance.timeOrigin || 0)",
        )
        return str(value or "")

    def get_action_outcome(self, action_id: str) -> Optional[bytes]:
        """返回 action_id 的已有 outcome，并刷新 LRU 顺序。调用方须持 action lock。"""
        payload = self.action_outcomes.get(action_id)
        if payload is not None:
            self.action_outcomes.move_to_end(action_id)
        return payload

    def put_action_outcome(self, action_id: str, payload: bytes) -> None:
        """写入有界 LRU outcome cache。调用方须持 action lock。"""
        if not action_id:
            return
        self.action_outcomes[action_id] = payload
        self.action_outcomes.move_to_end(action_id)
        while len(self.action_outcomes) > max(1, self.action_cache_limit):
            self.action_outcomes.popitem(last=False)

    def clear_action_outcomes(self) -> None:
        with self._action_lock:
            self.action_outcomes.clear()

    # -- 生命周期 --------------------------------------------------------

    def close(self) -> None:
        self.clear_action_outcomes()
        self.browser.close()


# 定位器解析脚本：按传入候选顺序尝试，返回首个可见元素的 getBoundingClientRect。
# modality 枚举值对应 proto LocatorModality：1=SEMANTIC 2=ATTRIBUTE 3=CSS 4=XPATH 5=VISUAL。
_LOCATE_JS = """
(() => {
  const candidates = %s;
  const rectOf = (el) => {
    if (!el) return null;
    const r = el.getBoundingClientRect();
    if (r.width <= 0 && r.height <= 0) return null;
    return {x: r.x, y: r.y, width: r.width, height: r.height};
  };
  const byText = (text) => {
    const wanted = (text || '').trim().toLowerCase();
    if (!wanted) return null;
    const nodes = document.querySelectorAll('button, a, [role=button], input[type=submit]');
    for (const n of nodes) {
      const label = (n.innerText || n.value || n.getAttribute('aria-label') || '').trim().toLowerCase();
      if (label === wanted || label.includes(wanted)) return n;
    }
    return null;
  };
  for (const [modality, value] of candidates) {
    try {
      let el = null;
      if (modality === 3 || modality === 2) {
        el = document.querySelector(value);
      } else if (modality === 4) {
        const r = document.evaluate(value, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null);
        el = r.singleNodeValue;
      } else if (modality === 1) {
        // "role:name" 或 "tag:text" 形式：取冒号后作为文本匹配的保底。
        const parts = String(value).split(':');
        const text = parts.length > 1 ? parts.slice(1).join(':') : value;
        el = byText(text);
      } else if (modality === 5) {
        el = byText(value);
      }
      const rect = rectOf(el);
      if (rect) return rect;
    } catch (e) { /* 单候选失败继续下一个 */ }
  }
  return null;
})()
"""

# 聚焦脚本：与 _LOCATE_JS 同一候选解析逻辑，命中后 focus() 并返回是否成功。
_FOCUS_JS = """
(() => {
  const candidates = %s;
  const byText = (text) => {
    const wanted = (text || '').trim().toLowerCase();
    if (!wanted) return null;
    const nodes = document.querySelectorAll('input, textarea, [contenteditable], button, a, [role=textbox]');
    for (const n of nodes) {
      const label = (n.innerText || n.value || n.getAttribute('aria-label') || n.name || '').trim().toLowerCase();
      if (label === wanted || label.includes(wanted)) return n;
    }
    return null;
  };
  for (const [modality, value] of candidates) {
    try {
      let el = null;
      if (modality === 3 || modality === 2) el = document.querySelector(value);
      else if (modality === 4) {
        const r = document.evaluate(value, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null);
        el = r.singleNodeValue;
      } else { const parts = String(value).split(':'); el = byText(parts.length>1?parts.slice(1).join(':'):value); }
      if (el && typeof el.focus === 'function') { el.focus(); return true; }
    } catch (e) {}
  }
  return false;
})()
"""

# 动作输入前的最终目标探测。除 bbox 外同时采集 visibility、occlusion、viewport、
# disabled、actionable 与 focus；任何字段不满足均由 server fail closed。
_ACTION_TARGET_JS = """
(() => {
  const candidates = %s;
  const byText = (text) => {
    const wanted = (text || '').trim().toLowerCase();
    if (!wanted) return null;
    const nodes = document.querySelectorAll(
      'button, a, select, input, textarea, [contenteditable], [role=button], [role=textbox], [role=combobox]'
    );
    for (const n of nodes) {
      const label = (n.innerText || n.value || n.getAttribute('aria-label') || n.name || '').trim().toLowerCase();
      if (label === wanted || label.includes(wanted)) return n;
    }
    return null;
  };
  const resolve = () => {
    for (const [modality, value] of candidates) {
      try {
        let el = null;
        if (modality === 3 || modality === 2) el = document.querySelector(value);
        else if (modality === 4) {
          const r = document.evaluate(value, document, null, XPathResult.FIRST_ORDERED_NODE_TYPE, null);
          el = r.singleNodeValue;
        } else {
          const parts = String(value).split(':');
          el = byText(parts.length > 1 ? parts.slice(1).join(':') : value);
        }
        if (el) return el;
      } catch (e) {}
    }
    return null;
  };
  const el = resolve();
  if (!el || !el.isConnected) return {found: false};
  const r = el.getBoundingClientRect();
  const style = getComputedStyle(el);
  const cx = r.left + r.width / 2;
  const cy = r.top + r.height / 2;
  const inViewport = r.width > 0 && r.height > 0 && r.right > 0 && r.bottom > 0 &&
    r.left < innerWidth && r.top < innerHeight;
  const visible = r.width > 0 && r.height > 0 && style.display !== 'none' &&
    style.visibility !== 'hidden' && Number(style.opacity || 1) > 0;
  let top = null;
  if (inViewport && cx >= 0 && cy >= 0 && cx < innerWidth && cy < innerHeight) {
    top = document.elementFromPoint(cx, cy);
  }
  const occluded = visible && !!top && top !== el && !el.contains(top) && !top.contains(el);
  const disabled = !!el.disabled || el.getAttribute('aria-disabled') === 'true';
  const tag = (el.tagName || '').toLowerCase();
  const role = (el.getAttribute('role') || '').toLowerCase();
  const actionable = !disabled && (
    ['button', 'a', 'input', 'textarea', 'select', 'option'].includes(tag) ||
    ['button', 'link', 'textbox', 'combobox', 'option', 'checkbox', 'radio', 'slider'].includes(role) ||
    el.isContentEditable || typeof el.onclick === 'function' || Number(el.tabIndex) >= 0 ||
    el.scrollHeight > el.clientHeight || el.scrollWidth > el.clientWidth
  );
  return {
    found: true,
    x: r.x, y: r.y, width: r.width, height: r.height,
    visible, occluded, inViewport, disabled, actionable,
    focused: document.activeElement === el,
    tag, value: typeof el.value === 'string' ? el.value : '',
    documentMarker: String(location.href) + '\\u0000' + String(performance.timeOrigin || 0)
  };
})()
"""
