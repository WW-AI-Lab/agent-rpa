"""局部 OCR 通道（multimodal-sensing tasks 5.3，design D3）。

引擎选型 RapidOCR（ONNX 本地推理、模型随包内置、MIT）：无网络调用，
契合"驱动侧同进程 OCR 保证与截图同刻对齐"的决策；引擎依赖缺失时
`available()` 如实返回 False，Caps.multimodal_ocr 据此声明，控制面降级（I-1 协商模型）。

坐标约定：与 Snapshot 各通道一致——BoundingBox 用 CSS 像素表达、随快照
声明的 DPR 换算到截图像素。ocr_regions 为 CSS 像素区域，本模块内部乘 DPR
裁剪设备像素截图，输出 box 再除回 CSS 像素，保证与 AxNode.box 同一坐标系。

I-5 / 局部化约束：只对调用方给定区域执行，绝不整页 OCR（成本护栏，
蓝图 12 §6）；空 regions 直接返回空结果。
"""

from __future__ import annotations

import io
import threading
from dataclasses import dataclass

_engine_lock = threading.Lock()
_engine = None
_engine_failed = False


@dataclass
class OcrSpanData:
    text: str
    box: tuple[float, float, float, float]  # x, y, width, height（CSS 像素）


def available() -> bool:
    """OCR 引擎是否可用（供 Caps.multimodal_ocr 如实声明）。

    只探测 import 是否成功，不加载模型：Capabilities 是轻调用，模型加载
    推迟到首次真正执行 OCR。
    """
    global _engine_failed
    if _engine_failed:
        return False
    try:
        import rapidocr  # noqa: F401
        import numpy  # noqa: F401
        import PIL  # noqa: F401
    except ImportError:
        _engine_failed = True
        return False
    return True


def _get_engine():
    """懒加载单例引擎：模型初始化 ~1s，进程内只做一次。"""
    global _engine, _engine_failed
    with _engine_lock:
        if _engine is None and not _engine_failed:
            try:
                from rapidocr import RapidOCR

                _engine = RapidOCR()
            except Exception:
                _engine_failed = True
        return _engine


def recognize_regions(
    screenshot_png: bytes,
    regions: list[tuple[float, float, float, float]],
    dpr: float = 1.0,
) -> list[OcrSpanData]:
    """对截图的给定区域执行 OCR，返回带 CSS 像素坐标的文本片段。

    regions 是 CSS 像素 (x, y, w, h)；截图是设备像素（CSS × dpr）。
    每个区域独立裁剪独立识别——区域间互不影响，且天然满足"返回的
    OcrText 全部落在请求区域内"的契约 scenario。
    """
    if not regions or not screenshot_png:
        return []
    engine = _get_engine()
    if engine is None:
        return []

    import numpy as np
    from PIL import Image

    img = Image.open(io.BytesIO(screenshot_png)).convert("RGB")
    scale = dpr if dpr > 0 else 1.0
    spans: list[OcrSpanData] = []
    for rx, ry, rw, rh in regions:
        # CSS → 设备像素，并夹取到图像范围内（越界区域按交集处理而非报错：
        # 调用方的包围盒可能因滚动/布局有亚像素偏差）。
        left = max(0, int(rx * scale))
        top = max(0, int(ry * scale))
        right = min(img.width, int((rx + rw) * scale))
        bottom = min(img.height, int((ry + rh) * scale))
        if right <= left or bottom <= top:
            continue
        crop = np.array(img.crop((left, top, right, bottom)))
        result = engine(crop)
        texts = result.txts or ()
        boxes = result.boxes if result.boxes is not None else []
        for text, quad in zip(texts, boxes):
            if not text:
                continue
            # quad 是 4 顶点多边形（设备像素、裁剪区局部坐标）；取外接矩形，
            # 平移回整图坐标再除 DPR 归一到 CSS 像素。
            xs = [float(p[0]) for p in quad]
            ys = [float(p[1]) for p in quad]
            x0, y0 = min(xs) + left, min(ys) + top
            x1, y1 = max(xs) + left, max(ys) + top
            spans.append(
                OcrSpanData(
                    text=str(text),
                    box=(x0 / scale, y0 / scale, (x1 - x0) / scale, (y1 - y0) / scale),
                )
            )
    return spans
