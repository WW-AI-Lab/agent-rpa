"""可信快照与受限 extraction DSL 的 hermetic 回归（change tasks 2.1-2.6）。"""

from __future__ import annotations

import base64
import json

from driver_cdp import perception
from driver_cdp.perception import (
    CHANNEL_AVAILABLE,
    CHANNEL_UNSTABLE,
    CH_AX_TREE,
    CH_DOM_SUMMARY,
    CH_SCREENSHOT,
    DIAG_DOM_MISSING,
    DIAG_REQUIRED_FIELD_MISSING,
    DIAG_SCHEMA_UNSUPPORTED,
    DIAG_SNAPSHOT_UNSTABLE,
    DIAG_TYPE_CONVERSION_FAILED,
    EXTRACTION_FAILED,
    EXTRACTION_PARTIAL,
    EXTRACTION_SUCCEEDED,
    PAGE_READY,
    PAGE_UNSTABLE,
)


class _Page:
    id = "page-1"
    cdp_session_id = "cdp-page-1"


class _Conn:
    def __init__(self) -> None:
        self.sent: list[tuple[str, dict]] = []

    def send(self, method, params=None, session_id=None, timeout=30.0):
        self.sent.append((method, params or {}))
        if method == "Page.captureScreenshot":
            return {"data": base64.b64encode(b"png-bytes").decode("ascii")}
        if method == "Page.navigate":
            return {"frameId": "frame-1", "loaderId": "loader-1"}
        return {}


class _Session:
    def __init__(self, values) -> None:
        self.id = "session-1"
        self.conn = _Conn()
        self.values = list(values)
        self.eval_expressions: list[str] = []
        self.registered: list[tuple[list[tuple[int, str]], str]] = []

    def eval_value(self, page, expression, **kw):
        self.eval_expressions.append(expression)
        if expression == "document.readyState":
            return "complete"
        if not self.values:
            raise AssertionError("fixture eval_value queue exhausted")
        return self.values.pop(0)

    def register_element(self, candidates, page_id):
        self.registered.append((candidates, page_id))
        return len(self.registered)


def _capture(document="doc-A", **overrides):
    raw = {
        "dpr": 2.0,
        "url": "https://example.test/products",
        "title": "Products",
        "documentToken": document,
        "capturedAtMs": 1700000000000,
        "nodes": [
            {
                "role": "button",
                "name": "Open",
                "css": "#open",
                "x": 10,
                "y": 20,
                "width": 100,
                "height": 30,
                "visible": True,
                "occluded": False,
                "inViewport": True,
                "disabled": False,
                "actionable": True,
                "modalDepth": 0,
            }
        ],
        "dom": '[ref=@0] tag="button" id="open"',
        "modals": [],
        "signals": [],
    }
    raw.update(overrides)
    return raw


def _meta(document="doc-A"):
    return {
        "url": "https://example.test/products",
        "title": "Products",
        "documentToken": document,
    }


def _extract_raw(result, document="doc-A", *, dom=True, schema_error=""):
    return {
        "domAvailable": dom,
        "result": result,
        "schemaError": schema_error,
        "schemaErrorPath": "$.scope",
        "url": "https://example.test/products",
        "title": "Products",
        "documentToken": document,
    }


def _list_schema():
    return json.dumps(
        {
            "version": 1,
            "type": "list",
            "scope": ".card",
            "items": {
                "type": "object",
                "fields": {
                    "title": {
                        "type": "string",
                        "scope": ".title",
                        "text": True,
                        "required": True,
                    },
                    "price": {
                        "type": "number",
                        "scope": ".price",
                        "text": True,
                        "regex": r"([0-9.]+)",
                        "required": True,
                    },
                    "href": {
                        "type": "string",
                        "scope": "a",
                        "attribute": "href",
                        "required": True,
                    },
                },
            },
        }
    )


def test_requested_channels_share_snapshot_epoch_and_raw_signals():
    raw = _capture(
        nodes=[
            {
                "role": "textbox",
                "name": "Search",
                "css": "#search",
                "x": 20,
                "y": 40,
                "width": 300,
                "height": 40,
                "visible": True,
                "occluded": True,
                "inViewport": True,
                "disabled": True,
                "actionable": False,
                "modalDepth": 0,
            }
        ],
        modals=[
            {
                "id": "#login",
                "x": 0,
                "y": 0,
                "width": 1280,
                "height": 720,
                "depth": 1,
                "visible": True,
                "global": True,
                "login": True,
                "challenge": False,
            }
        ],
        signals=[{"kind": "login", "reason": "password_field", "channels": [1, 3]}],
    )
    session = _Session([raw, _meta()])
    data = perception.snapshot(
        session, _Page(), channels=[CH_AX_TREE, CH_DOM_SUMMARY, CH_SCREENSHOT]
    )

    state = data.page_state
    assert state.status == PAGE_READY and state.epoch == 1
    assert state.snapshot_id and state.document_identity
    assert data.nodes[0].snapshot_id == state.snapshot_id
    assert data.nodes[0].epoch == state.epoch
    assert data.nodes[0].occluded is True
    assert data.nodes[0].disabled is True
    assert data.nodes[0].actionable is False
    requested = {CH_AX_TREE, CH_DOM_SUMMARY, CH_SCREENSHOT}
    for channel in [c for c in state.channels if c.channel in requested]:
        assert channel.availability == CHANNEL_AVAILABLE
        assert channel.snapshot_id == state.snapshot_id and channel.epoch == state.epoch
        assert channel.payload_hash
    assert state.modals[0].login and state.modals[0].global_modal
    assert state.raw_signals[0].kind == "login"


def test_navigation_submission_and_document_replacement_increment_epoch():
    session = _Session(
        [
            _capture("doc-A"),
            _meta("doc-A"),
            _capture("doc-A"),
            _meta("doc-A"),
            _capture("doc-B"),
            _meta("doc-B"),
        ]
    )
    page = _Page()
    perception.navigate(session, page, "https://example.test/one")
    first = perception.snapshot(session, page, channels=[CH_AX_TREE])
    perception.navigate(session, page, "https://example.test/two")
    second = perception.snapshot(session, page, channels=[CH_AX_TREE])
    replaced = perception.snapshot(session, page, channels=[CH_AX_TREE])
    assert first.page_state.epoch == 1
    assert second.page_state.epoch == 2
    assert replaced.page_state.epoch == 3
    assert second.page_state.snapshot_id != first.page_state.snapshot_id


def test_snapshot_navigation_race_retries_then_returns_unstable_without_refs():
    session = _Session(
        [_capture("doc-A"), _meta("doc-B"), _capture("doc-B"), _meta("doc-C")]
    )
    data = perception.snapshot(
        session, _Page(), channels=[CH_AX_TREE, CH_DOM_SUMMARY, CH_SCREENSHOT]
    )
    assert data.page_state.status == PAGE_UNSTABLE
    assert data.page_state.raw_signals[0].kind == "document_replaced"
    assert not data.nodes and not data.screenshot_png and data.dom_summary is None
    assert not session.registered, "不稳定尝试不得登记跨文档 ElementRef"
    requested = {CH_AX_TREE, CH_DOM_SUMMARY, CH_SCREENSHOT}
    assert all(
        status.availability == CHANNEL_UNSTABLE
        for status in data.page_state.channels
        if status.channel in requested
    )


def test_list_scope_attribute_regex_type_conversion_and_provenance():
    raw_result = {
        "present": True,
        "items": [
            {
                "present": True,
                "fields": {
                    "title": {"present": True, "value": "Widget", "locator": "#p1 .title"},
                    "price": {"present": True, "value": "$12.50", "locator": "#p1 .price"},
                    "href": {"present": True, "value": "/p/1", "locator": "#p1 a"},
                },
            },
            {
                "present": True,
                "fields": {
                    "title": {"present": True, "value": "Gadget", "locator": "#p2 .title"},
                    "price": {"present": True, "value": "$8", "locator": "#p2 .price"},
                    "href": {"present": True, "value": "/p/2", "locator": "#p2 a"},
                },
            },
        ],
    }
    session = _Session([_extract_raw(raw_result), _meta()])
    result = perception.extract(session, _Page(), _list_schema())

    assert result.status == EXTRACTION_SUCCEEDED
    assert result.data == [
        {"href": "/p/1", "price": 12.5, "title": "Widget"},
        {"href": "/p/2", "price": 8.0, "title": "Gadget"},
    ]
    assert len(result.provenance) == 6
    assert {p.source_kind for p in result.provenance} == {"text", "attribute"}
    assert all(p.snapshot_id == result.page_state.snapshot_id for p in result.provenance)
    assert all(p.epoch == result.page_state.epoch == 1 for p in result.provenance)
    assert all(p.source_channel == CH_DOM_SUMMARY for p in result.provenance)
    assert "schema" not in result.data_json()


def test_required_missing_and_conversion_failure_are_partial_with_stable_paths():
    schema = json.dumps(
        {
            "version": 1,
            "type": "object",
            "fields": {
                "title": {"type": "string", "scope": ".title", "text": True, "required": True},
                "price": {"type": "number", "scope": ".price", "text": True, "required": True},
                "stock": {"type": "integer", "scope": ".stock", "text": True, "required": True},
            },
        }
    )
    raw_result = {
        "present": True,
        "fields": {
            "title": {"present": True, "value": "Widget", "locator": "#title"},
            "price": {"present": False},
            "stock": {"present": True, "value": "many", "locator": "#stock"},
        },
    }
    session = _Session([_extract_raw(raw_result), _meta()])
    result = perception.extract(session, _Page(), schema)
    assert result.status == EXTRACTION_PARTIAL
    assert result.data == {"title": "Widget"}
    assert [(d.code, d.field_path) for d in result.diagnostics] == [
        (DIAG_REQUIRED_FIELD_MISSING, "$.price"),
        (DIAG_TYPE_CONVERSION_FAILED, "$.stock"),
    ]


def test_unsupported_schema_is_rejected_before_any_browser_evaluation():
    schema = json.dumps(
        {
            "version": 1,
            "type": "object",
            "fields": {
                "owned": {
                    "type": "string",
                    "text": True,
                    "javascript": "window.__owned = true",
                }
            },
        }
    )
    session = _Session([])
    result = perception.extract(session, _Page(), schema)
    assert result.status == EXTRACTION_FAILED
    assert result.diagnostics[0].code == DIAG_SCHEMA_UNSUPPORTED
    assert result.data is None and result.data_json() == "null"
    assert not session.eval_expressions and not session.conn.sent and not session.registered


def test_dom_missing_and_persistent_navigation_race_fail_closed():
    simple_schema = json.dumps(
        {
            "version": 1,
            "type": "object",
            "fields": {
                "title": {"type": "string", "text": True, "required": True}
            },
        }
    )
    missing = perception.extract(
        _Session([_extract_raw({}, dom=False)]), _Page(), simple_schema
    )
    assert missing.status == EXTRACTION_FAILED
    assert missing.diagnostics[0].code == DIAG_DOM_MISSING

    present = {"present": True, "fields": {"title": {"present": True, "value": "x", "locator": "#x"}}}
    racing_session = _Session(
        [
            _extract_raw(present, "doc-A"),
            _meta("doc-B"),
            _extract_raw(present, "doc-B"),
            _meta("doc-C"),
        ]
    )
    racing = perception.extract(racing_session, _Page(), simple_schema)
    assert racing.status == EXTRACTION_FAILED
    assert racing.diagnostics[0].code == DIAG_SNAPSHOT_UNSTABLE
    assert not racing_session.registered


def test_supported_extraction_uses_fixed_read_only_program():
    raw_result = {"present": True, "fields": {"title": {"present": True, "value": "x", "locator": "#x"}}}
    schema = json.dumps(
        {
            "version": 1,
            "type": "object",
            "fields": {"title": {"type": "string", "text": True}},
        }
    )
    session = _Session([_extract_raw(raw_result), _meta()])
    result = perception.extract(session, _Page(), schema)
    assert result.status == EXTRACTION_SUCCEEDED
    program = session.eval_expressions[0]
    assert "__praxisExtractionPlan" in program
    forbidden = (".click(", ".focus(", "dispatchEvent(", "window.open(", "location =", "location=")
    assert not any(token in program for token in forbidden)
    assert not session.conn.sent, "extract 不得发送输入或导航 CDP 命令"
