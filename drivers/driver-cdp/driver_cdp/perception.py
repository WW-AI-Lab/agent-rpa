"""导航与感知原语（tasks 3.2）：Navigate/Snapshot/Resolve/Assert/Extract/SaveState/CloseSession。

全部经 session 的"无 Runtime.enable"求值路径实现。Snapshot 一次求值同时取
精简可交互 AX 子树（role+name+box+可复用 CSS 候选）与 devicePixelRatio，再取截图，
保证多模态同一时刻、同一 DPR 对齐（守契约 Snapshot 语义）。
"""

from __future__ import annotations

import base64
import json
import os
import tempfile
import time
from dataclasses import dataclass, field

from .session import Page, Session


@dataclass
class AxNodeData:
    ref_id: int
    role: str
    name: str
    box: tuple[float, float, float, float]  # x, y, width, height


@dataclass
class SnapshotData:
    nodes: list[AxNodeData] = field(default_factory=list)
    screenshot_png: bytes = b""
    dpr: float = 1.0


# waitPolicy.until 枚举（proto WaitPolicy.Until）。
_UNTIL_UNSPECIFIED = 0
_UNTIL_LOAD = 1
_UNTIL_DOMCONTENTLOADED = 2
_UNTIL_NETWORKIDLE = 3


def navigate(
    session: Session,
    page: Page | None,
    url: str,
    until: int = _UNTIL_LOAD,
    timeout_ms: int = 30000,
) -> Page:
    """导航到 url；page 为空时新建标签页。返回目标 Page。"""
    if page is None:
        page = session.create_page(url="about:blank")
    session.conn.send("Page.navigate", {"url": url}, session_id=page.cdp_session_id)
    _wait_ready(session, page, until, timeout_ms)
    return page


def _wait_ready(session: Session, page: Page, until: int, timeout_ms: int) -> None:
    """轮询 document.readyState 达成 waitPolicy（不启用 Page 事件域，避免噪声）。"""
    if until == _UNTIL_DOMCONTENTLOADED:
        wanted = {"interactive", "complete"}
    else:
        wanted = {"complete"}
    deadline = time.monotonic() + max(0.1, timeout_ms / 1000.0)
    while time.monotonic() < deadline:
        try:
            state = session.eval_value(page, "document.readyState")
        except Exception:
            state = None
        if state in wanted:
            break
        time.sleep(0.05)
    # NETWORKIDLE：无事件域时用短暂静默近似（保底）。
    if until == _UNTIL_NETWORKIDLE:
        time.sleep(0.3)


def snapshot(session: Session, page: Page) -> SnapshotData:
    """采集对齐多模态包：AX 子树（含可复用 CSS 候选）+ 截图 + DPR。"""
    raw = session.eval_value(page, _AX_COLLECT_JS)
    dpr = 1.0
    nodes: list[AxNodeData] = []
    if isinstance(raw, dict):
        dpr = float(raw.get("dpr", 1.0)) or 1.0
        for item in raw.get("nodes", []):
            candidates = [(3, item["css"])] if item.get("css") else []
            ref_id = session.register_element(candidates, page.id)
            nodes.append(
                AxNodeData(
                    ref_id=ref_id,
                    role=item.get("role", ""),
                    name=item.get("name", ""),
                    box=(
                        float(item.get("x", 0.0)),
                        float(item.get("y", 0.0)),
                        float(item.get("width", 0.0)),
                        float(item.get("height", 0.0)),
                    ),
                )
            )
    shot = session.conn.send(
        "Page.captureScreenshot", {"format": "png"}, session_id=page.cdp_session_id
    )
    png = base64.b64decode(shot.get("data", "")) if shot.get("data") else b""
    return SnapshotData(nodes=nodes, screenshot_png=png, dpr=dpr)


def resolve(session: Session, page: Page, candidates: list[tuple[int, str]]) -> int:
    """登记定位器束，返回稳定 ElementRef id（延迟/可重解析绑定）。"""
    return session.register_element(candidates, page.id)


def assert_expression(session: Session, page: Page, expression: str) -> bool:
    """求值断言表达式为布尔。异常或非真值 → False。"""
    try:
        val = session.eval_value(page, f"!!({expression})")
    except Exception:
        return False
    return bool(val)


def extract(session: Session, page: Page, schema: str) -> str:
    """按 schema 抽取结构化数据，返回 JSON 字符串。

    本 change 提供最小可用实现：回传页面基础信息（title/url）与 schema 回声，
    细化留给下游 multimodal-sensing / interpreter。
    """
    try:
        info = session.eval_value(page, "({title: document.title, url: location.href})")
    except Exception:
        info = {}
    return json.dumps({"schema": schema, "page": info}, ensure_ascii=False)


def save_state(session: Session, page: Page | None, store_dir: str | None = None) -> str:
    """持久化 cookies + localStorage，返回状态引用路径（不含明文机密）。

    机密（如登录态）以浏览器管理的 cookie 形式存在，本身不是我们注入的明文；
    返回的是文件路径引用，绝不把 secretRef 明文写入（守 I-5）。
    """
    store_dir = store_dir or tempfile.mkdtemp(prefix="praxis-state-")
    os.makedirs(store_dir, exist_ok=True)
    state: dict = {"session": session.id, "profile": session.profile}
    try:
        cookies = session.conn.send("Storage.getCookies", {})
        state["cookies"] = cookies.get("cookies", [])
    except Exception:
        state["cookies"] = []
    if page is not None:
        try:
            ls = session.eval_value(page, _LOCALSTORAGE_JS)
            state["localStorage"] = ls or {}
        except Exception:
            state["localStorage"] = {}
    path = os.path.join(store_dir, f"{session.id}.state.json")
    with open(path, "w", encoding="utf-8") as fh:
        json.dump(state, fh, ensure_ascii=False)
    return f"state://{path}"


# 采集精简可交互 AX 子树：role+accessible name + 包围盒 + 唯一 CSS 选择器。
_AX_COLLECT_JS = r"""
(() => {
  const cssPath = (el) => {
    if (el.id) return '#' + CSS.escape(el.id);
    const parts = [];
    let node = el;
    while (node && node.nodeType === 1 && parts.length < 6) {
      let sel = node.nodeName.toLowerCase();
      const parent = node.parentNode;
      if (parent) {
        const sameTag = Array.from(parent.children).filter(c => c.nodeName === node.nodeName);
        if (sameTag.length > 1) sel += ':nth-of-type(' + (sameTag.indexOf(node) + 1) + ')';
      }
      parts.unshift(sel);
      node = node.parentElement;
    }
    return parts.join(' > ');
  };
  const roleOf = (el) => el.getAttribute('role') ||
    ({BUTTON:'button', A:'link', INPUT:'textbox', TEXTAREA:'textbox', SELECT:'combobox'}[el.nodeName] || el.nodeName.toLowerCase());
  const nameOf = (el) => (el.getAttribute('aria-label') || el.innerText || el.value ||
    el.getAttribute('name') || el.getAttribute('placeholder') || '').trim().slice(0, 120);
  const interactive = document.querySelectorAll(
    'a, button, input, textarea, select, [role], [tabindex], [contenteditable]');
  const nodes = [];
  for (const el of interactive) {
    const r = el.getBoundingClientRect();
    if (r.width <= 0 && r.height <= 0) continue;
    nodes.push({role: roleOf(el), name: nameOf(el), css: cssPath(el),
                x: r.x, y: r.y, width: r.width, height: r.height});
    if (nodes.length >= 200) break;
  }
  // 保底：页面无可交互元素时，至少给 body 一个节点，保证 AX 树非空 + 带 box。
  if (nodes.length === 0 && document.body) {
    const r = document.body.getBoundingClientRect();
    nodes.push({role: 'document', name: (document.title||'').slice(0,120), css: 'body',
                x: r.x, y: r.y, width: Math.max(1, r.width), height: Math.max(1, r.height)});
  }
  return {dpr: window.devicePixelRatio || 1, nodes};
})()
"""

_LOCALSTORAGE_JS = r"""
(() => { const o = {}; for (let i=0;i<localStorage.length;i++){const k=localStorage.key(i);o[k]=localStorage.getItem(k);} return o; })()
"""


@dataclass
class FetchResult:
    status: int
    headers: dict[str, str] = field(default_factory=dict)
    body: bytes = b""


def fetch_via_page(
    session: Session,
    page: Page,
    url: str,
    method: str = "GET",
    headers: dict[str, str] | None = None,
    body: bytes | None = None,
    timeout_ms: int = 30000,
) -> FetchResult:
    """经会话所属 Chromium 的 fetch() 发起请求（守 spec "Fetch 走浏览器自身"）。

    在页面上下文用 window.fetch，天然共享该 Chrome 的 TLS/H2 指纹与 cookies，
    不使用驱动侧独立 HTTP 栈。响应体以 base64 回传，避免二进制在 JS 边界损坏。
    """
    request = {
        "url": url,
        "method": (method or "GET").upper(),
        "headers": headers or {},
        "bodyB64": base64.b64encode(body).decode("ascii") if body else None,
    }
    expr = _FETCH_JS % json.dumps(request)
    result = session.evaluate(
        page, expr, return_by_value=True, await_promise=True, timeout=timeout_ms / 1000.0
    )
    val = result.get("value") or {}
    body_b64 = val.get("bodyB64", "")
    return FetchResult(
        status=int(val.get("status", 0)),
        headers={str(k): str(v) for k, v in (val.get("headers") or {}).items()},
        body=base64.b64decode(body_b64) if body_b64 else b"",
    )


_FETCH_JS = r"""
(async () => {
  const req = %s;
  const init = {method: req.method, headers: req.headers};
  if (req.bodyB64) {
    const bin = atob(req.bodyB64);
    const arr = new Uint8Array(bin.length);
    for (let i=0;i<bin.length;i++) arr[i] = bin.charCodeAt(i);
    init.body = arr;
  }
  const resp = await fetch(req.url, init);
  const buf = await resp.arrayBuffer();
  let binary = '';
  const bytes = new Uint8Array(buf);
  for (let i=0;i<bytes.length;i++) binary += String.fromCharCode(bytes[i]);
  const headers = {};
  resp.headers.forEach((v, k) => { headers[k] = v; });
  return {status: resp.status, headers, bodyB64: btoa(binary)};
})()
"""
