"""安全语义动作的受控 headful Chrome gate。

只访问本地 HTTP fixture，验证零输入拒绝、click/type/select/scroll
真实效果、分阶段 outcome、action_id 去重与生产时间尺度。
显式设 `PRAXIS_CDP_INTEGRATION=1` 才运行。
"""

from __future__ import annotations

import http.server
import os
import tempfile
import threading
import time

import grpc
import pytest

from driver_cdp.proto import browsernode_pb2 as pb
from driver_cdp.proto import browsernode_pb2_grpc as pb_grpc
from driver_cdp.server import serve

pytestmark = pytest.mark.integration

_PAGE = """<!doctype html><html><head><title>semantic-actions</title>
<style>
body { margin: 0; min-height: 2400px; font-family: sans-serif; }
#container { width: 420px; height: 180px; overflow: auto; border: 1px solid #888; }
#inner { height: 1800px; position: relative; }
#nested-last { position: absolute; top: 1600px; }
#offscreen { position: absolute; top: 2100px; }
#covered { position: absolute; left: 520px; top: 40px; }
#cover { position: absolute; left: 500px; top: 20px; width: 220px; height: 120px; z-index: 10; background: rgba(0,0,0,.8); }
</style></head><body>
<button id="click" onclick="document.querySelector('#status').textContent='clicked'">Click me</button>
<span id="status">idle</span>
<input id="field" aria-label="Field">
<select id="choice" aria-label="Choice"><option value="a">Alpha</option><option value="b">Beta</option></select>
<div id="container"><div id="inner"><button id="nested-last">Nested last</button></div></div>
<button id="offscreen">Offscreen</button>
<button id="covered">Covered</button><div id="cover">cover</div>
<script>
window.__selectInput = 0; window.__selectChange = 0;
choice.addEventListener('input', () => window.__selectInput++);
choice.addEventListener('change', () => window.__selectChange++);
</script></body></html>"""


class _Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):  # noqa: N802
        body = _PAGE.encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args):
        pass


@pytest.fixture(scope="module")
def semantic_page_url():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_address[1]}/"
    finally:
        server.shutdown()


@pytest.fixture()
def semantic_browser(semantic_page_url):
    tmp = tempfile.mkdtemp(prefix="praxis-semantic-")
    uds = os.path.join(tmp, "d.sock")
    server, service = serve(uds)
    channel = grpc.insecure_channel(f"unix:{uds}")
    stub = pb_grpc.BrowserNodeStub(channel)
    launch = stub.LaunchSession(
        pb.LaunchSessionRequest(
            identity=pb.IdentitySpec(profile="mac-m4-chrome-stable", seed="semantic-actions"),
            tier=pb.TIER_T2,
        ),
        timeout=40,
    )
    session = launch.session
    page = stub.Navigate(
        pb.NavigateRequest(
            session=session,
            url=semantic_page_url,
            wait_policy=pb.WaitPolicy(until=pb.WaitPolicy.UNTIL_LOAD, timeout_ms=15000),
        ),
        timeout=30,
    ).page
    snap = stub.Snapshot(
        pb.SnapshotRequest(
            session=session,
            page=page,
            channels=[pb.SNAPSHOT_CHANNEL_AX_TREE, pb.SNAPSHOT_CHANNEL_DOM_SUMMARY],
        ),
        timeout=30,
    ).snapshot
    try:
        yield stub, session, page, snap.page_state
    finally:
        stub.CloseSession(pb.CloseSessionRequest(session=session))
        channel.close()
        service.shutdown()
        server.stop(0).wait()


def _resolve(stub, session, page, state, selector):
    element = stub.Resolve(
        pb.ResolveRequest(
            session=session,
            page=page,
            locator=pb.LocatorBundle(
                candidates=[
                    pb.Locator(
                        modality=pb.LOCATOR_MODALITY_CSS,
                        value=selector,
                        confidence=1,
                    )
                ]
            ),
        )
    ).element
    element.snapshot_id = state.snapshot_id
    element.epoch = state.epoch
    return element


def _intent(action_id, kind, state, **kwargs):
    return pb.ActionIntent(
        action_id=action_id,
        kind=kind,
        expected_snapshot_id=state.snapshot_id,
        expected_epoch=state.epoch,
        deadline_unix_ms=int(time.time() * 1000) + 15000,
        **kwargs,
    )


def _phases(outcome):
    return [stage.phase for stage in outcome.stages]


def test_real_click_type_select_scroll_and_zero_event_rejections(semantic_browser):
    stub, session, page, state = semantic_browser

    click = _resolve(stub, session, page, state, "#click")
    click_req = pb.HumanClickRequest(
        session=session,
        page=page,
        element=click,
        intent=_intent(
            "real-click",
            pb.SEMANTIC_ACTION_KIND_CLICK,
            state,
            postcondition=pb.Assertion(
                expression="document.querySelector('#status').textContent === 'clicked'"
            ),
        ),
    )
    started = time.monotonic()
    clicked = stub.HumanClick(click_req, timeout=30).outcome
    elapsed = time.monotonic() - started
    assert clicked.terminal_state == pb.ACTION_TERMINAL_STATE_ASSERTED
    assert clicked.side_effect_state == pb.SIDE_EFFECT_STATE_COMPLETE
    assert clicked.postcondition_state == pb.ACTION_POSTCONDITION_STATE_ASSERTED
    assert clicked.input_event_count >= 3
    assert pb.ACTION_PHASE_INPUT_COMPLETED in _phases(clicked)
    assert pb.ACTION_PHASE_STABLE in _phases(clicked)
    assert pb.ACTION_PHASE_ASSERTED in _phases(clicked)
    assert elapsed >= 0.1, "生产时间尺度不得用 test-only 瞬时加速"

    duplicate = stub.HumanClick(click_req, timeout=10).outcome
    assert duplicate.duplicate is True
    assert duplicate.input_event_count == clicked.input_event_count

    stale_intent = _intent("stale-click", pb.SEMANTIC_ACTION_KIND_CLICK, state)
    stale_intent.expected_epoch = state.epoch + 1
    stale = stub.HumanClick(
        pb.HumanClickRequest(
            session=session, page=page, element=click, intent=stale_intent
        ),
        timeout=10,
    ).outcome
    assert stale.error_code == pb.ACTION_ERROR_CODE_STALE_REF
    assert stale.side_effect_state == pb.SIDE_EFFECT_STATE_NONE
    assert stale.input_event_count == 0

    unknown = pb.ElementRef(
        id=999999, snapshot_id=state.snapshot_id, epoch=state.epoch
    )
    missing = stub.HumanClick(
        pb.HumanClickRequest(
            session=session,
            page=page,
            element=unknown,
            intent=_intent("unknown-click", pb.SEMANTIC_ACTION_KIND_CLICK, state),
        ),
        timeout=10,
    ).outcome
    assert missing.error_code == pb.ACTION_ERROR_CODE_STALE_REF
    assert missing.side_effect_state == pb.SIDE_EFFECT_STATE_NONE
    assert missing.input_event_count == 0

    covered = _resolve(stub, session, page, state, "#covered")
    blocked = stub.HumanClick(
        pb.HumanClickRequest(
            session=session,
            page=page,
            element=covered,
            intent=_intent("covered-click", pb.SEMANTIC_ACTION_KIND_CLICK, state),
        ),
        timeout=10,
    ).outcome
    assert blocked.error_code == pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE
    assert blocked.side_effect_state == pb.SIDE_EFFECT_STATE_NONE
    assert blocked.input_event_count == 0

    field = _resolve(stub, session, page, state, "#field")
    typed = stub.HumanType(
        pb.HumanTypeRequest(
            session=session,
            page=page,
            element=field,
            text="safe",
            intent=_intent(
                "real-type",
                pb.SEMANTIC_ACTION_KIND_TYPE,
                state,
                require_focus=True,
                postcondition=pb.Assertion(
                    expression="document.querySelector('#field').value === 'safe'"
                ),
            ),
        ),
        timeout=30,
    ).outcome
    assert typed.terminal_state == pb.ACTION_TERMINAL_STATE_ASSERTED
    assert typed.characters_input >= 4
    assert typed.input_path == pb.ACTION_INPUT_PATH_CDP_FALLBACK

    choice = _resolve(stub, session, page, state, "#choice")
    selected = stub.HumanClick(
        pb.HumanClickRequest(
            session=session,
            page=page,
            element=choice,
            intent=_intent(
                "real-select",
                pb.SEMANTIC_ACTION_KIND_SELECT,
                state,
                require_focus=True,
                select=pb.SelectOption(value="b"),
                postcondition=pb.Assertion(
                    expression="document.querySelector('#choice').value === 'b'"
                ),
            ),
        ),
        timeout=20,
    ).outcome
    assert selected.terminal_state == pb.ACTION_TERMINAL_STATE_ASSERTED
    assert selected.selected_value == "b"
    assert selected.select_input_events == 1
    assert selected.select_change_events == 1

    container = _resolve(stub, session, page, state, "#container")
    scrolled = stub.HumanScroll(
        pb.HumanScrollRequest(
            session=session,
            page=page,
            target=container,
            intent=_intent(
                "real-nested-scroll",
                pb.SEMANTIC_ACTION_KIND_SCROLL,
                state,
                scroll=pb.ScrollIntent(
                    direction=pb.SCROLL_DIRECTION_DOWN,
                    distance=600,
                    unit=pb.SCROLL_UNIT_CSS_PIXEL,
                    container=container,
                ),
                postcondition=pb.Assertion(
                    expression="Math.abs(window.scrollY) < 1 && "
                    "document.querySelector('#container').scrollTop >= 540 && "
                    "document.querySelector('#container').scrollTop <= 660"
                ),
            ),
        ),
        timeout=30,
    ).outcome
    assert scrolled.terminal_state == pb.ACTION_TERMINAL_STATE_ASSERTED
    assert scrolled.actual_scroll_delta_y == pytest.approx(600, abs=2)
    assert scrolled.actual_scroll_container.id == container.id
    assert scrolled.input_event_count > 1

    scrolled_up = stub.HumanScroll(
        pb.HumanScrollRequest(
            session=session,
            page=page,
            target=container,
            intent=_intent(
                "real-nested-scroll-up",
                pb.SEMANTIC_ACTION_KIND_SCROLL,
                state,
                scroll=pb.ScrollIntent(
                    direction=pb.SCROLL_DIRECTION_UP,
                    distance=250,
                    unit=pb.SCROLL_UNIT_CSS_PIXEL,
                    container=container,
                ),
                postcondition=pb.Assertion(
                    expression="Math.abs(window.scrollY) < 1 && "
                    "document.querySelector('#container').scrollTop >= 340 && "
                    "document.querySelector('#container').scrollTop <= 360"
                ),
            ),
        ),
        timeout=30,
    ).outcome
    assert scrolled_up.terminal_state == pb.ACTION_TERMINAL_STATE_ASSERTED
    assert scrolled_up.actual_scroll_delta_y == pytest.approx(-250, abs=2)
    assert scrolled_up.actual_scroll_container.id == container.id

    offscreen = _resolve(stub, session, page, state, "#offscreen")
    offscreen_click = stub.HumanClick(
        pb.HumanClickRequest(
            session=session,
            page=page,
            element=offscreen,
            intent=_intent(
                "offscreen-click", pb.SEMANTIC_ACTION_KIND_CLICK, state
            ),
        ),
        timeout=10,
    ).outcome
    assert offscreen_click.error_code == pb.ACTION_ERROR_CODE_TARGET_NOT_ACTIONABLE
    assert offscreen_click.side_effect_state == pb.SIDE_EFFECT_STATE_NONE
    assert offscreen_click.input_event_count == 0

    into_view = stub.HumanScroll(
        pb.HumanScrollRequest(
            session=session,
            page=page,
            target=offscreen,
            intent=_intent(
                "real-into-view",
                pb.SEMANTIC_ACTION_KIND_SCROLL,
                state,
                scroll=pb.ScrollIntent(scroll_into_view_target=offscreen),
            ),
        ),
        timeout=20,
    ).outcome
    assert into_view.terminal_state == pb.ACTION_TERMINAL_STATE_STABLE
    assert into_view.input_event_count > 1
    assert into_view.side_effect_state == pb.SIDE_EFFECT_STATE_COMPLETE
