"""安全语义动作的无浏览器 input-probe 测试。"""

from __future__ import annotations

from types import SimpleNamespace

import pytest

from driver_cdp import humanize, perception, server as server_mod
from driver_cdp.errors import DriverError
from driver_cdp.proto import browsernode_pb2 as pb
from driver_cdp.server import BrowserNodeService
from driver_cdp.session import Page, Session


class _Browser:
    connection = None

    def __init__(self):
        self.closed = False

    def close(self):
        self.closed = True


class _Context:
    def __init__(self):
        self.active = True

    def is_active(self):
        return self.active

    def abort(self, code, message):  # pragma: no cover - unexpected path helper
        raise RuntimeError((code, message))


def _target(*, focused=True, in_viewport=True, actionable=True, occluded=False):
    return {
        "found": True,
        "x": 10,
        "y": 20,
        "width": 100,
        "height": 30,
        "visible": True,
        "occluded": occluded,
        "inViewport": in_viewport,
        "disabled": False,
        "actionable": actionable,
        "focused": focused,
        "tag": "button",
    }


@pytest.fixture
def action_env(monkeypatch):
    browser = _Browser()
    session = Session(
        id="session-1", browser=browser, profile="p", seed="s", tier=3
    )
    page = Page(id="page-1", cdp_session_id="cdp-page-1")
    session.pages[page.id] = page
    session.default_page_id = page.id
    ref = session.register_element([(pb.LOCATOR_MODALITY_CSS, "#target")], page.id)
    state = perception._page_epoch_state(session, page)
    state.epoch = 7
    state.last_snapshot_id = "snap-7"
    focused = {"value": True}
    session.inspect_action_target = lambda _page, _ref: _target(
        focused=focused["value"]
    )
    session.focus_element = lambda _page, _ref: focused.__setitem__("value", True)
    session.eval_value = lambda _page, expression, **_kw: (
        "complete" if expression == "document.readyState" else None
    )
    service = BrowserNodeService()
    service._sessions[session.id] = session
    return SimpleNamespace(
        service=service,
        session=session,
        page=page,
        ref=ref,
        context=_Context(),
        focused=focused,
        monkeypatch=monkeypatch,
    )


def _intent(action_id, kind):
    return pb.ActionIntent(
        action_id=action_id,
        kind=kind,
        expected_snapshot_id="snap-7",
        expected_epoch=7,
    )


def _element(env, ref=None):
    return pb.ElementRef(
        id=ref or env.ref, snapshot_id="snap-7", epoch=7
    )


def test_capabilities_declare_semantic_actions_and_cdp_fallback():
    caps = BrowserNodeService().Capabilities(
        pb.CapabilitiesRequest(), _Context()
    ).caps

    assert caps.action_epoch is True
    assert caps.semantic_select is True
    assert caps.semantic_scroll is True
    assert caps.action_outcome is True
    assert list(caps.action_input_paths) == [pb.ACTION_INPUT_PATH_CDP_FALLBACK]


def test_native_os_input_path_uses_contract_enum(action_env):
    action_env.session.last_injection_path = "os_level"

    assert server_mod._input_path(action_env.session) == pb.ACTION_INPUT_PATH_NATIVE_OS


def test_unresolved_ref_rejects_with_zero_input_events(action_env):
    env = action_env
    injected = {"count": 0}
    env.session.inspect_action_target = lambda _page, _ref: None
    env.monkeypatch.setattr(
        humanize,
        "human_click",
        lambda *_a, **_kw: injected.__setitem__("count", injected["count"] + 1),
    )

    response = env.service.HumanClick(
        pb.HumanClickRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            element=_element(env),
            intent=_intent("click-stale", pb.SEMANTIC_ACTION_KIND_CLICK),
        ),
        env.context,
    )

    assert response.outcome.error_code == pb.ACTION_ERROR_CODE_STALE_REF
    assert response.outcome.side_effect_state == pb.SIDE_EFFECT_STATE_NONE
    assert response.outcome.input_event_count == 0
    assert injected["count"] == 0


def test_duplicate_action_id_injects_once_and_reuses_outcome(action_env):
    env = action_env
    injected = {"count": 0}

    def click(*_args, **_kwargs):
        injected["count"] += 1
        env.session.last_injection_path = "cdp_fallback"

    env.monkeypatch.setattr(humanize, "human_click", click)
    request = pb.HumanClickRequest(
        session=pb.SessionHandle(id=env.session.id),
        page=pb.PageRef(id=env.page.id),
        element=_element(env),
        intent=_intent("click-once", pb.SEMANTIC_ACTION_KIND_CLICK),
    )

    first = env.service.HumanClick(request, env.context)
    second = env.service.HumanClick(request, env.context)

    assert first.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE
    assert second.outcome.duplicate is True
    assert second.outcome.terminal_state == first.outcome.terminal_state
    assert injected["count"] == 1


def test_actual_click_boundary_guard_stops_press_after_cancellation(action_env):
    env = action_env
    injected = {"count": 0}

    def click_probe(*_args, input_guard=None, **_kwargs):
        env.context.active = False
        input_guard()
        injected["count"] += 1

    env.monkeypatch.setattr(humanize, "human_click", click_probe)
    response = env.service.HumanClick(
        pb.HumanClickRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            element=_element(env),
            intent=_intent("click-boundary-cancel", pb.SEMANTIC_ACTION_KIND_CLICK),
        ),
        env.context,
    )

    assert response.outcome.error_code == pb.ACTION_ERROR_CODE_CANCELLED
    assert response.outcome.input_event_count == 0
    assert response.outcome.side_effect_state == pb.SIDE_EFFECT_STATE_NONE
    assert injected["count"] == 0


def test_navigation_after_final_click_advances_observed_epoch(action_env):
    env = action_env
    marker = {"value": "doc-before"}
    env.session.inspect_action_target = lambda _page, _ref: {
        **_target(),
        "documentMarker": marker["value"],
    }
    env.session.document_marker = lambda _page: marker["value"]

    def click_probe(session, *_args, input_guard=None, **_kwargs):
        input_guard()
        marker["value"] = "doc-after"
        session.last_injection_path = "cdp_fallback"

    env.monkeypatch.setattr(humanize, "human_click", click_probe)
    response = env.service.HumanClick(
        pb.HumanClickRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            element=_element(env),
            intent=_intent("click-nav", pb.SEMANTIC_ACTION_KIND_CLICK),
        ),
        env.context,
    )

    assert response.outcome.navigation_state == pb.ACTION_NAVIGATION_STATE_COMPLETED
    assert response.outcome.observed_epoch == 8
    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE


def test_finish_polls_loading_until_domcontentloaded(action_env):
    env = action_env
    states = ["loading", "interactive"]
    env.session.eval_value = lambda _page, expression, **_kw: (
        states.pop(0)
        if expression == "document.readyState" and states
        else "interactive"
        if expression == "document.readyState"
        else None
    )

    def click_probe(session, *_args, input_guard=None, **_kwargs):
        input_guard()
        session.last_injection_path = "cdp_fallback"

    env.monkeypatch.setattr(humanize, "human_click", click_probe)
    intent = _intent("click-wait", pb.SEMANTIC_ACTION_KIND_CLICK)
    intent.wait_policy.CopyFrom(
        pb.WaitPolicy(
            until=pb.WaitPolicy.UNTIL_DOMCONTENTLOADED,
            timeout_ms=250,
        )
    )
    response = env.service.HumanClick(
        pb.HumanClickRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            element=_element(env),
            intent=intent,
        ),
        env.context,
    )

    assert not states
    assert response.outcome.stability_state == pb.ACTION_STABILITY_STATE_STABLE
    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE


def test_legacy_request_executes_with_degraded_outcome(action_env):
    env = action_env
    env.monkeypatch.setattr(
        humanize,
        "human_click",
        lambda session, *_args, **_kwargs: setattr(
            session, "last_injection_path", "cdp_fallback"
        ),
    )

    response = env.service.HumanClick(
        pb.HumanClickRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            element=pb.ElementRef(id=env.ref),
        ),
        env.context,
    )

    assert response.outcome.degraded is True
    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE


def test_action_cache_is_bounded(action_env):
    env = action_env
    env.session.action_cache_limit = 2
    for action_id in ("a", "b", "c"):
        env.session.put_action_outcome(
            action_id, pb.ActionOutcome(action_id=action_id).SerializeToString()
        )

    assert list(env.session.action_outcomes) == ["b", "c"]


def test_partial_type_stops_when_context_is_cancelled(action_env):
    env = action_env

    class _TypingSynth:
        def sample_typing(self, *_args, **_kwargs):
            return [SimpleNamespace(char=c, dt_ms=0) for c in "abc"]

    env.service._synth = _TypingSynth()

    def type_probe(
        _session,
        _page,
        _ref,
        _text,
        _secret,
        _resolver,
        synth,
        _params,
        input_guard=None,
        **_kwargs,
    ):
        count = 0
        for _sample in synth.sample_typing("abc", None):
            input_guard()
            count += 1
            if count == 1:
                env.context.active = False

    env.monkeypatch.setattr(humanize, "human_type", type_probe)
    response = env.service.HumanType(
        pb.HumanTypeRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            element=_element(env),
            text="abc",
            intent=_intent("type-cancel", pb.SEMANTIC_ACTION_KIND_TYPE),
        ),
        env.context,
    )

    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_CANCELLED
    assert response.outcome.error_code == pb.ACTION_ERROR_CODE_CANCELLED
    assert response.outcome.characters_input == 1
    assert response.outcome.side_effect_state == pb.SIDE_EFFECT_STATE_PARTIAL


def test_partial_type_stops_when_focus_drifts(action_env):
    env = action_env

    def type_probe(
        _session,
        _page,
        _ref,
        _text,
        _secret,
        _resolver,
        _synth,
        _params,
        input_guard=None,
        **_kwargs,
    ):
        input_guard()
        env.focused["value"] = False
        input_guard()

    env.monkeypatch.setattr(humanize, "human_type", type_probe)
    response = env.service.HumanType(
        pb.HumanTypeRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            element=_element(env),
            text="ab",
            intent=_intent("type-focus-drift", pb.SEMANTIC_ACTION_KIND_TYPE),
        ),
        env.context,
    )

    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_FAILED
    assert response.outcome.error_code == pb.ACTION_ERROR_CODE_FOCUS_LOST
    assert response.outcome.characters_input == 1
    assert response.outcome.side_effect_state == pb.SIDE_EFFECT_STATE_PARTIAL


@pytest.mark.parametrize(
    "selector",
    [pb.SelectOption(), pb.SelectOption(label="duplicate")],
)
def test_ambiguous_or_missing_select_option_has_zero_events(action_env, selector):
    env = action_env
    env.session.eval_value = lambda _page, expression, **_kw: (
        {"ok": False, "error": "ambiguous_option", "events": 0}
        if "const selector =" in expression
        else "complete"
        if expression == "document.readyState"
        else None
    )
    intent = _intent("select-invalid", pb.SEMANTIC_ACTION_KIND_SELECT)
    intent.select.CopyFrom(selector)

    response = env.service.HumanClick(
        pb.HumanClickRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            element=_element(env),
            intent=intent,
        ),
        env.context,
    )

    assert response.outcome.error_code == pb.ACTION_ERROR_CODE_INVALID_INTENT
    assert response.outcome.input_event_count == 0
    assert response.outcome.side_effect_state == pb.SIDE_EFFECT_STATE_NONE


def test_native_select_reports_exact_input_change_and_selected_value(action_env):
    env = action_env
    # require_focus 表示首个选择副作用前必须完成焦点校验，
    # 不要求调用方在 driver 执行 focus() 之前已聚焦。
    env.focused["value"] = False
    env.session.eval_value = lambda _page, expression, **_kw: (
        {
            "ok": True,
            "value": "sku-2",
            "index": 1,
            "inputEvents": 1,
            "changeEvents": 1,
            "verified": True,
        }
        if "const selector =" in expression
        else "complete"
        if expression == "document.readyState"
        else None
    )
    intent = _intent("select-ok", pb.SEMANTIC_ACTION_KIND_SELECT)
    intent.select.value = "sku-2"
    intent.require_focus = True

    response = env.service.HumanClick(
        pb.HumanClickRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            element=_element(env),
            intent=intent,
        ),
        env.context,
    )

    assert response.outcome.selected_value == "sku-2"
    assert response.outcome.select_input_events == 1
    assert response.outcome.select_change_events == 1
    assert response.outcome.input_event_count == 2
    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE
    assert env.focused["value"] is True


def test_native_select_response_lost_reports_unknown_side_effect_and_deduplicates(
    action_env,
):
    env = action_env
    commits = {"count": 0}

    def evaluate(_page, expression, **_kw):
        if "native-select-prepare" in expression:
            return {"ok": True, "value": "sku-2", "index": 1}
        if "native-select-commit" in expression:
            commits["count"] += 1
            raise DriverError("Runtime.evaluate response lost")
        if expression == "document.readyState":
            return "complete"
        return None

    env.session.eval_value = evaluate
    intent = _intent("select-response-lost", pb.SEMANTIC_ACTION_KIND_SELECT)
    intent.select.value = "sku-2"
    request = pb.HumanClickRequest(
        session=pb.SessionHandle(id=env.session.id),
        page=pb.PageRef(id=env.page.id),
        element=_element(env),
        intent=intent,
    )

    first = env.service.HumanClick(request, env.context).outcome
    duplicate = env.service.HumanClick(request, env.context).outcome

    assert pb.ACTION_PHASE_INPUT_STARTED in [stage.phase for stage in first.stages]
    assert first.terminal_state == pb.ACTION_TERMINAL_STATE_FAILED
    assert first.error_code == pb.ACTION_ERROR_CODE_UNKNOWN
    assert first.side_effect_state == pb.SIDE_EFFECT_STATE_UNKNOWN
    assert first.input_event_count > 0
    assert first.input_path == pb.ACTION_INPUT_PATH_CDP_FALLBACK
    assert duplicate.duplicate is True
    assert duplicate.side_effect_state == pb.SIDE_EFFECT_STATE_UNKNOWN
    assert commits["count"] == 1


def test_nested_scroll_reports_container_delta_without_root_scroll(action_env):
    env = action_env
    container = env.session.register_element(
        [(pb.LOCATOR_MODALITY_CSS, "#nested")], env.page.id
    )
    position = {"x": 0.0, "y": 25.0, "rootX": 0.0, "rootY": 3.0}
    sleeps = []

    class _ScrollSynth:
        def sample_scroll(self, total, _params):
            if total == pytest.approx(120.0):
                return [
                    SimpleNamespace(dy=60.0, dt_ms=7.0),
                    SimpleNamespace(dy=60.0, dt_ms=11.0),
                ]
            assert total == pytest.approx(-40.0)
            return [
                SimpleNamespace(dy=-20.0, dt_ms=5.0),
                SimpleNamespace(dy=-20.0, dt_ms=9.0),
            ]

    env.service._synth = _ScrollSynth()
    env.monkeypatch.setattr(server_mod.time, "sleep", lambda delay: sleeps.append(delay))

    deltas = []

    def evaluate(_page, expression, **_kw):
        if expression == "document.readyState":
            return "complete"
        if "viewportWidth" in expression:
            return {
                "ok": True,
                **position,
                "viewportWidth": 300,
                "viewportHeight": 200,
                "pageWidth": 300,
                "pageHeight": 200,
            }
        return None

    env.session.eval_value = evaluate

    def scroll_step(_session, _page, element_ref, dx, dy):
        assert element_ref == container
        deltas.append((dx, dy))
        position["x"] += dx
        position["y"] += dy
        return {"ok": True, **position}

    env.service._scroll_step = scroll_step
    intent = _intent("scroll-nested", pb.SEMANTIC_ACTION_KIND_SCROLL)
    intent.scroll.CopyFrom(
        pb.ScrollIntent(
            direction=pb.SCROLL_DIRECTION_DOWN,
            distance=120,
            unit=pb.SCROLL_UNIT_CSS_PIXEL,
            container=pb.ElementRef(id=container),
        )
    )
    response = env.service.HumanScroll(
        pb.HumanScrollRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            target=_element(env, container),
            intent=intent,
        ),
        env.context,
    )

    assert response.outcome.actual_scroll_container.id == container
    assert response.outcome.actual_scroll_delta_y == pytest.approx(120.0)
    assert response.outcome.actual_scroll_position_y == pytest.approx(145.0)
    assert deltas == pytest.approx([(0.0, 60.0), (0.0, 60.0)])
    assert position["rootY"] == 3.0
    assert sleeps == pytest.approx([0.007, 0.011])
    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE

    up_intent = _intent("scroll-nested-up", pb.SEMANTIC_ACTION_KIND_SCROLL)
    up_intent.scroll.CopyFrom(
        pb.ScrollIntent(
            direction=pb.SCROLL_DIRECTION_UP,
            distance=40,
            unit=pb.SCROLL_UNIT_CSS_PIXEL,
            container=pb.ElementRef(id=container),
        )
    )
    up = env.service.HumanScroll(
        pb.HumanScrollRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            target=_element(env, container),
            intent=up_intent,
        ),
        env.context,
    ).outcome

    assert up.actual_scroll_delta_y == pytest.approx(-40.0)
    assert up.actual_scroll_position_y == pytest.approx(105.0)
    assert deltas[-2:] == pytest.approx([(0.0, -20.0), (0.0, -20.0)])
    assert position["rootY"] == 3.0
    assert sleeps == pytest.approx([0.007, 0.011, 0.005, 0.009])


def test_viewport_scroll_uses_page_lease_without_synthetic_element_ref(action_env):
    env = action_env
    position = {"x": 0.0, "y": 10.0, "rootX": 0.0, "rootY": 10.0}

    class _ScrollSynth:
        def sample_scroll(self, total, _params):
            assert total == pytest.approx(90.0)
            return [SimpleNamespace(dy=90.0, dt_ms=5.0)]

    env.service._synth = _ScrollSynth()
    env.monkeypatch.setattr(server_mod.time, "sleep", lambda _delay: None)

    def metrics(_session, _page, element_ref):
        assert element_ref == 0
        return {
            "ok": True,
            **position,
            "viewportWidth": 300,
            "viewportHeight": 200,
            "pageWidth": 300,
            "pageHeight": 1200,
        }

    def scroll_step(_session, _page, element_ref, dx, dy):
        assert element_ref == 0
        position["x"] += dx
        position["y"] += dy
        position["rootX"] += dx
        position["rootY"] += dy
        return {"ok": True, **position}

    env.service._scroll_metrics = metrics
    env.service._scroll_step = scroll_step
    intent = _intent("scroll-viewport", pb.SEMANTIC_ACTION_KIND_SCROLL)
    intent.scroll.CopyFrom(
        pb.ScrollIntent(
            direction=pb.SCROLL_DIRECTION_DOWN,
            distance=90,
            unit=pb.SCROLL_UNIT_CSS_PIXEL,
        )
    )
    response = env.service.HumanScroll(
        pb.HumanScrollRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            intent=intent,
        ),
        env.context,
    )

    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE
    assert response.outcome.actual_scroll_delta_y == pytest.approx(90.0)
    assert response.outcome.input_event_count == 1


def test_epoch_change_during_segmented_scroll_stops_remaining_input(action_env):
    env = action_env
    position = {"y": 0.0}
    steps = {"count": 0}

    class _ScrollSynth:
        def sample_scroll(self, _total, _params):
            return [
                SimpleNamespace(dy=120.0, dt_ms=0.0),
                SimpleNamespace(dy=120.0, dt_ms=0.0),
            ]

    env.service._synth = _ScrollSynth()

    def evaluate(_page, expression, **_kw):
        if expression == "document.readyState":
            return "complete"
        if "const dx =" in expression:
            steps["count"] += 1
            position["y"] += 120
            if steps["count"] == 1:
                perception._page_epoch_state(env.session, env.page).epoch = 8
            return {"ok": True, "x": 0, "y": position["y"]}
        if "viewportWidth" in expression:
            return {
                "ok": True,
                "x": 0,
                "y": position["y"],
                "viewportWidth": 300,
                "viewportHeight": 200,
                "pageWidth": 300,
                "pageHeight": 200,
            }
        return None

    env.session.eval_value = evaluate
    intent = _intent("scroll-race", pb.SEMANTIC_ACTION_KIND_SCROLL)
    intent.scroll.CopyFrom(
        pb.ScrollIntent(
            direction=pb.SCROLL_DIRECTION_DOWN,
            distance=240,
            unit=pb.SCROLL_UNIT_CSS_PIXEL,
        )
    )
    response = env.service.HumanScroll(
        pb.HumanScrollRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            target=_element(env),
            intent=intent,
        ),
        env.context,
    )

    assert steps["count"] == 1
    assert response.outcome.error_code == pb.ACTION_ERROR_CODE_EPOCH_CHANGED
    assert response.outcome.side_effect_state == pb.SIDE_EFFECT_STATE_PARTIAL
    assert response.outcome.input_event_count == 1


def test_scroll_into_view_only_is_valid_without_distance_triple(action_env):
    env = action_env
    position = {"y": 0.0}
    sampled = []
    deltas = []

    class _ScrollSynth:
        def sample_scroll(self, total, _params):
            sampled.append(total)
            return [
                SimpleNamespace(dy=45.0, dt_ms=5.0),
                SimpleNamespace(dy=45.0, dt_ms=7.0),
            ]

    env.service._synth = _ScrollSynth()
    env.monkeypatch.setattr(server_mod.time, "sleep", lambda _delay: None)

    def evaluate(_page, expression, **_kw):
        if expression == "document.readyState":
            return "complete"
        if "viewportWidth" in expression:
            return {
                "ok": True,
                "x": 0,
                "y": position["y"],
                "viewportWidth": 300,
                "viewportHeight": 200,
                "pageWidth": 300,
                "pageHeight": 200,
            }
        return None

    env.session.eval_value = evaluate
    plans = iter(
        [
            {"ok": True, "inViewport": False, "dx": 0.0, "dy": 90.0},
            {"ok": True, "inViewport": True, "dx": 0.0, "dy": 0.0},
        ]
    )
    env.service._scroll_into_view_plan = lambda *_args: next(plans)

    def into_view_step(_session, _page, element_ref, dx, dy):
        assert element_ref == env.ref
        deltas.append((dx, dy))
        position["y"] += dy
        return {"ok": True, "rootY": position["y"]}

    env.service._scroll_into_view_step = into_view_step
    intent = _intent("scroll-into", pb.SEMANTIC_ACTION_KIND_SCROLL)
    intent.scroll.scroll_into_view_target.id = env.ref
    response = env.service.HumanScroll(
        pb.HumanScrollRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            target=_element(env),
            intent=intent,
        ),
        env.context,
    )

    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE
    assert response.outcome.input_event_count == 2
    assert response.outcome.actual_scroll_delta_y == pytest.approx(90.0)
    assert sampled == pytest.approx([90.0])
    assert deltas == pytest.approx([(0.0, 45.0), (0.0, 45.0)])
    assert "scrollIntoView(" not in server_mod._SCROLL_INTO_VIEW_PLAN_JS
    assert "behavior:'auto'" not in server_mod._SCROLL_INTO_VIEW_STEP_JS


def test_legacy_scroll_uses_humanize_with_actual_boundary_guard(action_env):
    env = action_env
    events = {"count": 0}

    def scroll_probe(session, *_args, input_guard=None, **_kwargs):
        input_guard()
        events["count"] += 1
        session.last_injection_path = "cdp_fallback"

    env.monkeypatch.setattr(humanize, "human_scroll", scroll_probe)
    response = env.service.HumanScroll(
        pb.HumanScrollRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            target=pb.ElementRef(id=env.ref),
        ),
        env.context,
    )

    assert response.outcome.degraded is True
    assert response.outcome.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE
    assert response.outcome.input_event_count == 1
    assert events["count"] == 1


def test_legacy_scroll_reresolution_race_maps_to_structured_outcome(action_env):
    env = action_env
    env.monkeypatch.setattr(
        humanize,
        "human_scroll",
        lambda *_args, **_kwargs: (_ for _ in ()).throw(
            humanize.TargetNotActionableError("gone")
        ),
    )
    response = env.service.HumanScroll(
        pb.HumanScrollRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            target=pb.ElementRef(id=env.ref),
        ),
        env.context,
    )

    assert response.outcome.error_code == pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE
    assert response.outcome.side_effect_state == pb.SIDE_EFFECT_STATE_NONE
    assert response.outcome.input_event_count == 0


def test_partial_scroll_triple_rejects_even_with_into_view(action_env):
    env = action_env
    intent = _intent("scroll-partial", pb.SEMANTIC_ACTION_KIND_SCROLL)
    intent.scroll.direction = pb.SCROLL_DIRECTION_DOWN
    intent.scroll.scroll_into_view_target.id = env.ref

    response = env.service.HumanScroll(
        pb.HumanScrollRequest(
            session=pb.SessionHandle(id=env.session.id),
            page=pb.PageRef(id=env.page.id),
            target=_element(env),
            intent=intent,
        ),
        env.context,
    )

    assert response.outcome.error_code == pb.ACTION_ERROR_CODE_INVALID_INTENT
    assert response.outcome.input_event_count == 0
    assert response.outcome.side_effect_state == pb.SIDE_EFFECT_STATE_NONE


def test_close_session_clears_action_cache(action_env):
    env = action_env
    env.session.put_action_outcome("cached", pb.ActionOutcome(action_id="cached").SerializeToString())

    env.service.CloseSession(
        pb.CloseSessionRequest(session=pb.SessionHandle(id=env.session.id)), env.context
    )

    assert not env.session.action_outcomes
    assert env.session.browser.closed is True
