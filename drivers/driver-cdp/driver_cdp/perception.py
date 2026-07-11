"""导航与感知原语（tasks 3.2 + multimodal-sensing tasks 5.2/5.3）。

全部经 session 的"无 Runtime.enable"求值路径实现。Snapshot 在单次 JS 求值
（渲染进程单线程 = 布局不会中途变化的稳定窗口）内同时取 AX 子树、DOM 摘要
与 devicePixelRatio，紧随其后截图，保证多模态同一时刻、同一 DPR 对齐。

通道选择（SnapshotRequest.channels）：未设置 = 既有语义（AX+截图）；设置时
AX 恒必含，截图/DOM 摘要/OCR/网络按请求裁剪。OCR 只对 ocr_regions 局部执行
（禁止整页，蓝图 12 §6）；OCR 需要像素但未请求截图通道时，内部截图仅用于
识别、不进返回（"只返回所请求的通道"）。

dom_summary 展平约定（与控制面融合原语、fake 驱动共享的格式契约）：
- 可交互元素行：缩进 + `[ref=N] tag="button" id="submit" ...`（key="value" 对，
  绝不含 value 属性——输入框值可能是机密，结构上排除而非过滤，I-5）；
- shadow 边界：`#shadow-root host="<tag#id>" frame="<chain>"` / `#end-shadow-root`；
- iframe 边界：`#iframe src="..." frame="<chain>"` / `#end-iframe`，
  受限（跨源）iframe 标注 ` UNREACHABLE` 而非静默省略；
- frame 归属链形如 `main>iframe#pay`，随嵌套加深。
"""

from __future__ import annotations

import base64
import json
import os
import tempfile
import time
from dataclasses import dataclass, field

from . import ocr as ocr_mod
from .netmon import NetworkSignalData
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
    dom_summary: str | None = None
    ocr: list[ocr_mod.OcrSpanData] = field(default_factory=list)
    network: list[NetworkSignalData] = field(default_factory=list)


# waitPolicy.until 枚举（proto WaitPolicy.Until）。
_UNTIL_UNSPECIFIED = 0
_UNTIL_LOAD = 1
_UNTIL_DOMCONTENTLOADED = 2
_UNTIL_NETWORKIDLE = 3

# SnapshotChannel 枚举值镜像（proto SnapshotChannel）。
CH_AX_TREE = 1
CH_SCREENSHOT = 2
CH_DOM_SUMMARY = 3
CH_OCR = 4
CH_NETWORK = 5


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


def _ensure_netmon(session: Session):
    """惰性挂载会话级网络监视器（只在 network 通道被请求时创建）。"""
    mon = getattr(session, "praxis_netmon", None)
    if mon is None:
        from .netmon import NetworkMonitor

        mon = NetworkMonitor(session.conn)
        session.praxis_netmon = mon  # type: ignore[attr-defined]
    return mon


def snapshot(
    session: Session,
    page: Page,
    channels: list[int] | None = None,
    ocr_regions: list[tuple[float, float, float, float]] | None = None,
) -> SnapshotData:
    """采集对齐多模态包，按 channels 分级裁剪（未设置 = 既有语义 AX+截图）。

    对齐保证：AX 子树与 DOM 摘要在同一次 JS 求值内产出（渲染进程单线程，
    求值期间布局不变），截图紧随其后；OCR 直接消费该截图字节，网络信号
    带独立时间戳由上层与快照时刻对照。
    """
    requested = set(channels or ())
    legacy = not requested
    want_screenshot = legacy or CH_SCREENSHOT in requested
    want_dom = CH_DOM_SUMMARY in requested
    # OCR 局部化硬约束：无 regions 即不执行（禁止整页 OCR）。
    want_ocr = CH_OCR in requested and bool(ocr_regions)
    want_network = CH_NETWORK in requested

    if want_network:
        _ensure_netmon(session).enable(page.cdp_session_id)

    raw = session.eval_value(page, _AX_COLLECT_JS)
    dpr = 1.0
    nodes: list[AxNodeData] = []
    dom_summary: str | None = None
    if isinstance(raw, dict):
        dpr = float(raw.get("dpr", 1.0)) or 1.0
        ref_ids: list[int] = []
        for item in raw.get("nodes", []):
            candidates = [(3, item["css"])] if item.get("css") else []
            ref_id = session.register_element(candidates, page.id)
            ref_ids.append(ref_id)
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
        if want_dom:
            # JS 侧只知道节点序号；ref_id 由 Python 分配，这里把占位
            # [ref=@i] 回填为真实 ref，保证 dom_summary 与 ax_tree 同引用系。
            text = str(raw.get("dom", ""))
            for i, ref_id in enumerate(ref_ids):
                text = text.replace(f"[ref=@{i}]", f"[ref={ref_id}]")
            dom_summary = text

    png = b""
    if want_screenshot or want_ocr:
        shot = session.conn.send(
            "Page.captureScreenshot", {"format": "png"}, session_id=page.cdp_session_id
        )
        png = base64.b64decode(shot.get("data", "")) if shot.get("data") else b""

    ocr_spans: list[ocr_mod.OcrSpanData] = []
    if want_ocr:
        ocr_spans = ocr_mod.recognize_regions(png, list(ocr_regions or []), dpr)

    network: list[NetworkSignalData] = []
    if want_network:
        network = _ensure_netmon(session).drain(page.cdp_session_id)

    return SnapshotData(
        nodes=nodes,
        # OCR 内部截图不外泄：未请求截图通道时返回空（只返回所请求的通道）。
        screenshot_png=png if want_screenshot else b"",
        dpr=dpr,
        dom_summary=dom_summary,
        ocr=ocr_spans,
        network=network,
    )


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


# 采集精简可交互 AX 子树 + 展平 DOM 摘要（同一次求值内完成，保证对齐）。
# 展平语义（tasks 5.2）：穿透 shadow root（open）、进入同源 iframe（坐标平移
# 回主文档系），跨源/受限 iframe 标注 UNREACHABLE 而非静默省略；每个可交互
# 元素在 dom 行携带稳定属性 key="value" 对（不含 value 属性——输入值可能是
# 机密，结构上排除）。[ref=@i] 是节点序号占位，Python 侧回填真实 ElementRef。
_AX_COLLECT_JS = r"""
(() => {
  const MAX_NODES = 200;
  const STABLE_ATTRS = ['id','name','type','role','placeholder','aria-label',
                        'data-testid','href','title','alt','for','action'];
  const cssPath = (el) => {
    if (el.id) return '#' + CSS.escape(el.id);
    const parts = [];
    let node = el;
    while (node && node.nodeType === 1 && parts.length < 6) {
      let sel = node.nodeName.toLowerCase();
      const parent = node.parentNode;
      if (parent && parent.children) {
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
  const attrsOf = (el) => {
    const parts = ['tag="' + el.nodeName.toLowerCase() + '"'];
    for (const a of STABLE_ATTRS) {
      const v = el.getAttribute(a);
      if (v) parts.push(a + '="' + String(v).slice(0, 80).replace(/"/g, '&quot;') + '"');
    }
    return parts.join(' ');
  };
  const isInteractive = (el) => {
    try {
      return el.matches('a, button, input, textarea, select, [role], [tabindex], [contenteditable]');
    } catch (e) { return false; }
  };

  const nodes = [];
  const lines = [];
  const walk = (root, frame, depth, offX, offY) => {
    if (nodes.length >= MAX_NODES) return;
    const kids = root.children ? Array.from(root.children) : [];
    for (const el of kids) {
      if (nodes.length >= MAX_NODES) return;
      const indent = '  '.repeat(depth);
      const r = el.getBoundingClientRect();
      if (isInteractive(el) && (r.width > 0 || r.height > 0)) {
        const idx = nodes.length;
        nodes.push({role: roleOf(el), name: nameOf(el), css: cssPath(el),
                    x: r.x + offX, y: r.y + offY, width: r.width, height: r.height});
        lines.push(indent + '[ref=@' + idx + '] ' + attrsOf(el));
      }
      if (el.shadowRoot) {
        const host = el.nodeName.toLowerCase() + (el.id ? '#' + el.id : '');
        lines.push(indent + '#shadow-root host="' + host + '" frame="' + frame + '"');
        walk(el.shadowRoot, frame, depth + 1, offX, offY);
        lines.push(indent + '#end-shadow-root');
        continue;
      }
      if (el.nodeName === 'IFRAME' || el.nodeName === 'FRAME') {
        const src = String(el.getAttribute('src') || '').slice(0, 120);
        const chain = frame + '>iframe' + (el.id ? '#' + el.id : '');
        let doc = null;
        try { doc = el.contentDocument; } catch (e) { doc = null; }
        if (doc && doc.documentElement) {
          lines.push(indent + '#iframe src="' + src + '" frame="' + chain + '"');
          walk(doc, chain, depth + 1, r.x + offX, r.y + offY);
          lines.push(indent + '#end-iframe');
        } else {
          lines.push(indent + '#iframe src="' + src + '" frame="' + chain + '" UNREACHABLE');
        }
        continue;
      }
      walk(el, frame, depth, offX, offY);
    }
  };
  walk(document, 'main', 0, 0, 0);

  // 保底：页面无可交互元素时，至少给 body 一个节点，保证 AX 树非空 + 带 box。
  if (nodes.length === 0 && document.body) {
    const r = document.body.getBoundingClientRect();
    nodes.push({role: 'document', name: (document.title||'').slice(0,120), css: 'body',
                x: r.x, y: r.y, width: Math.max(1, r.width), height: Math.max(1, r.height)});
    lines.push('[ref=@0] tag="body"');
  }
  return {dpr: window.devicePixelRatio || 1, nodes, dom: lines.join('\n')};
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
