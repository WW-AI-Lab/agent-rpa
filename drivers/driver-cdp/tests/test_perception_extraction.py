"""受限 extraction DSL、诊断、provenance 与零副作用拒绝测试。"""

from __future__ import annotations

import json
from copy import deepcopy

import pytest

from driver_cdp import perception
from driver_cdp.perception import CH_AX_TREE, CH_DOM_SUMMARY


class _Page:
    id = "page-extract"
    cdp_session_id = "cdp-extract"


class _Conn:
    def __init__(self) -> None:
        self.calls: list[str] = []

    def send(self, method, params=None, session_id=None, timeout=30.0):
        self.calls.append(method)
        return {}


class _ScriptedSession:
    id = "session-extract"

    def __init__(self, results: list[object] | None = None) -> None:
        self.conn = _Conn()
        self._results = list(results or [])
        self.eval_calls: list[str] = []
        self.registered: list[tuple[list[tuple[int, str]], str]] = []

    def eval_value(self, page, expression, **kw):
        self.eval_calls.append(expression)
        if not self._results:
            raise AssertionError("fixture 没有剩余 eval_value 结果")
        value = self._results.pop(0)
        if isinstance(value, BaseException):
            raise value
        return deepcopy(value)

    def register_element(self, candidates, page_id):
        self.registered.append((list(candidates), page_id))
        return len(self.registered)


def _meta(token: str) -> dict:
    return {
        "url": f"https://shop.test/{token}",
        "title": token,
        "documentToken": token,
    }


def _snapshot_raw(token: str) -> dict:
    return {
        "dpr": 1,
        "nodes": [{
            "role": "heading", "name": "Catalog", "css": "h1",
            "x": 1, "y": 1, "width": 100, "height": 20,
            "visible": True, "occluded": False, "inViewport": True,
            "disabled": False, "actionable": False, "modalDepth": 0,
        }],
        "dom": '[ref=@0] tag="h1"',
        "url": f"https://shop.test/{token}",
        "title": token,
        "documentToken": token,
        "capturedAtMs": 1_720_000_000_000,
        "modals": [],
        "signals": [],
    }


def _extract_raw(token: str, result: dict, *, dom_available: bool = True) -> dict:
    return {
        "domAvailable": dom_available,
        "result": result,
        "schemaError": "",
        "schemaErrorPath": "$",
        "url": f"https://shop.test/{token}",
        "title": token,
        "documentToken": token,
    }


def _prime_snapshot(session: _ScriptedSession):
    return perception.snapshot(
        session, _Page(), channels=[CH_AX_TREE, CH_DOM_SUMMARY]
    )


def _full_schema() -> str:
    return json.dumps({
        "version": "1",
        "type": "object",
        "scope": "#catalog",
        "fields": {
            "title": {
                "type": "string", "scope": "h1", "text": True, "required": True,
            },
            "items": {
                "type": "list", "scope": ".card", "required": True,
                "items": {
                    "type": "object",
                    "fields": {
                        "name": {
                            "type": "string", "scope": ".name", "text": True,
                            "required": True,
                        },
                        "price": {
                            "type": "number", "scope": ".price", "text": True,
                            "regex": "([0-9,.]+)", "required": True,
                        },
                        "href": {
                            "type": "string", "scope": "a", "attribute": "href",
                            "required": True,
                        },
                        "stock": {
                            "type": "integer", "scope": ".stock", "text": True,
                            "required": True,
                        },
                        "active": {
                            "type": "boolean", "scope": ".active",
                            "attribute": "data-active", "required": True,
                        },
                    },
                },
            },
        },
    })


def _present_scalar(value: object, locator: str) -> dict:
    return {"present": True, "value": value, "locator": locator}


def test_object_list_scope_regex_types_and_field_provenance():
    extraction = {
        "present": True,
        "fields": {
            "title": _present_scalar("  Summer catalog  ", "#catalog > h1"),
            "items": {
                "present": True,
                "items": [{
                    "present": True,
                    "fields": {
                        "name": _present_scalar("Widget", ".card > .name"),
                        "price": _present_scalar("US $1,234.50", ".card > .price"),
                        "href": _present_scalar("/item/42", ".card > a"),
                        "stock": _present_scalar("2,048", ".card > .stock"),
                        "active": _present_scalar("yes", ".card > .active"),
                    },
                }],
            },
        },
    }
    session = _ScriptedSession([
        _snapshot_raw("doc-a"), _meta("doc-a"),
        _extract_raw("doc-a", extraction), _meta("doc-a"),
    ])
    snap = _prime_snapshot(session)

    result = perception.extract(
        session,
        _Page(),
        _full_schema(),
        snapshot_id=snap.page_state.snapshot_id,
        epoch=snap.page_state.epoch,
    )

    assert result.status == perception.EXTRACTION_SUCCEEDED
    assert result.diagnostics == []
    assert result.data == {
        "items": [{
            "active": True,
            "href": "/item/42",
            "name": "Widget",
            "price": 1234.5,
            "stock": 2048,
        }],
        "title": "Summer catalog",
    }
    assert json.loads(result.data_json()) == result.data
    assert result.data_json() != _full_schema(), "不得回显 schema 冒充结果"
    assert len(result.provenance) == 6
    assert all(
        item.snapshot_id == snap.page_state.snapshot_id
        and item.epoch == snap.page_state.epoch
        and item.source_locator
        and item.ref_id > 0
        and item.source_channel == CH_DOM_SUMMARY
        for item in result.provenance
    )
    by_path = {item.field_path: item for item in result.provenance}
    assert by_path["$.items[0].price"].conversion == "regex->number"
    assert by_path["$.items[0].href"].source_kind == perception.SOURCE_ATTRIBUTE
    assert by_path["$.items[0].href"].attribute == "href"
    assert by_path["$.title"].source_kind == perception.SOURCE_TEXT
    assert result.page_state.snapshot_id == snap.page_state.snapshot_id
    assert result.page_state.epoch == snap.page_state.epoch


def test_required_missing_and_type_failure_return_partial_with_stable_paths():
    schema = json.dumps({
        "version": 1,
        "type": "object",
        "fields": {
            "title": {"type": "string", "scope": "h1", "text": True, "required": True},
            "sku": {"type": "string", "scope": ".sku", "text": True, "required": True},
            "price": {"type": "number", "scope": ".price", "text": True, "required": True},
        },
    })
    raw = _extract_raw("doc-a", {
        "present": True,
        "fields": {
            "title": _present_scalar("Widget", "h1"),
            "sku": {"present": False},
            "price": _present_scalar("not-a-number", ".price"),
        },
    })
    session = _ScriptedSession([raw, _meta("doc-a")])

    result = perception.extract(session, _Page(), schema)

    assert result.status == perception.EXTRACTION_PARTIAL
    assert result.data == {"title": "Widget"}
    assert [(item.code, item.field_path) for item in result.diagnostics] == [
        (perception.DIAG_TYPE_CONVERSION_FAILED, "$.price"),
        (perception.DIAG_REQUIRED_FIELD_MISSING, "$.sku"),
    ]
    assert [item.field_path for item in result.provenance] == ["$.title"]


def test_contract_css_locator_maps_to_text_scope_without_opening_script_execution():
    schema = {
        "version": "1",
        "type": "object",
        "fields": {
            "title": {
                "locator": {"kind": "css", "value": "h1"},
                "type": "string",
                "required": True,
            }
        },
    }
    normalized = perception._normalize_schema(json.dumps(schema))

    assert normalized["fields"]["title"] == {
        "type": "string",
        "required": True,
        "scope": "h1",
        "text": True,
    }


@pytest.mark.parametrize("kind", ["xpath", "javascript", "text"])
def test_contract_locator_rejects_non_css_engines(kind):
    schema = {
        "version": "1",
        "type": "object",
        "fields": {
            "title": {
                "locator": {"kind": kind, "value": "h1"},
                "type": "string",
            }
        },
    }

    with pytest.raises(perception._SchemaError):
        perception._normalize_schema(json.dumps(schema))


@pytest.mark.parametrize(
    "schema",
    [
        {"version": 1, "type": "object", "fields": {
            "x": {"type": "string", "text": True, "javascript": "alert(1)"}
        }},
        {"version": 2, "type": "object", "fields": {
            "x": {"type": "string", "text": True}
        }},
        {"version": 1, "type": "string", "attribute": "password"},
        {"version": 1, "type": "string", "text": True, "regex": "(a+)+"},
    ],
)
def test_unsupported_schema_is_rejected_before_any_browser_side_effect(schema):
    session = _ScriptedSession()

    result = perception.extract(session, _Page(), json.dumps(schema))

    assert result.status == perception.EXTRACTION_FAILED
    assert result.data is None and result.data_json() == "null"
    assert result.diagnostics[0].code == perception.DIAG_SCHEMA_UNSUPPORTED
    assert session.eval_calls == []
    assert session.conn.calls == []
    assert session.registered == []


def test_dom_missing_returns_structured_failure_without_input_side_effect():
    session = _ScriptedSession([
        _extract_raw("doc-a", {"present": False}, dom_available=False)
    ])
    schema = json.dumps({
        "version": 1,
        "type": "object",
        "fields": {"title": {"type": "string", "scope": "h1", "text": True}},
    })

    result = perception.extract(session, _Page(), schema)

    assert result.status == perception.EXTRACTION_FAILED
    assert [(item.code, item.field_path) for item in result.diagnostics] == [
        (perception.DIAG_DOM_MISSING, "$")
    ]
    assert result.page_state.degraded is True
    assert session.conn.calls == [] and session.registered == []
    assert len(session.eval_calls) == 1


def test_document_change_after_bound_snapshot_returns_stale_snapshot():
    extraction = {"present": True, "fields": {
        "title": _present_scalar("new document", "h1")
    }}
    session = _ScriptedSession([
        _snapshot_raw("doc-a"), _meta("doc-a"),
        _extract_raw("doc-b", extraction), _meta("doc-b"),
    ])
    snap = _prime_snapshot(session)
    schema = json.dumps({
        "version": 1,
        "type": "object",
        "fields": {
            "title": {"type": "string", "scope": "h1", "text": True, "required": True},
        },
    })

    result = perception.extract(
        session,
        _Page(),
        schema,
        snapshot_id=snap.page_state.snapshot_id,
        epoch=snap.page_state.epoch,
    )

    assert result.status == perception.EXTRACTION_FAILED
    assert [item.code for item in result.diagnostics] == [perception.DIAG_STALE_SNAPSHOT]
    assert result.data is None and result.provenance == []
    assert session.conn.calls == []


def test_repeated_document_replacement_returns_snapshot_unstable():
    schema = json.dumps({
        "version": 1,
        "type": "object",
        "fields": {
            "title": {"type": "string", "scope": "h1", "text": True, "required": True},
        },
    })
    extraction_a = _extract_raw("doc-a", {
        "present": True, "fields": {"title": _present_scalar("A", "h1")}
    })
    extraction_b = _extract_raw("doc-b", {
        "present": True, "fields": {"title": _present_scalar("B", "h1")}
    })
    session = _ScriptedSession([
        extraction_a, _meta("doc-b"),
        extraction_b, _meta("doc-c"),
    ])

    result = perception.extract(session, _Page(), schema)

    assert result.status == perception.EXTRACTION_FAILED
    assert [item.code for item in result.diagnostics] == [
        perception.DIAG_SNAPSHOT_UNSTABLE
    ]
    assert result.data is None and result.provenance == []
    assert result.page_state.status == perception.PAGE_DEGRADED
    assert session.registered == []
    assert len(session.eval_calls) == 4
