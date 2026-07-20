"""BrowserNode gRPC adapter must preserve the perception safety envelope."""

import json

from driver_cdp import perception
from driver_cdp import server
from driver_cdp.proto import browsernode_pb2 as pb


def _ready_state(*, blocked: bool = False) -> perception.PageStateData:
    state = perception.PageStateData(
        status=perception.PAGE_READY,
        snapshot_id="snap-7",
        epoch=7,
        url="https://example.test/form",
        title="Form",
        document_identity="doc-7",
        captured_at_ms=1234,
        channels=[
            perception.ChannelStatusData(
                channel=perception.CH_AX_TREE,
                availability=perception.CHANNEL_AVAILABLE,
                payload_hash="ax-hash",
                snapshot_id="snap-7",
                epoch=7,
            ),
            perception.ChannelStatusData(
                channel=perception.CH_DOM_SUMMARY,
                availability=perception.CHANNEL_AVAILABLE,
                payload_hash="dom-hash",
                snapshot_id="snap-7",
                epoch=7,
            ),
        ],
    )
    if blocked:
        state.modals.append(
            perception.ModalSignalData(
                signal_id="#login",
                box=(0, 0, 1280, 720),
                depth=1,
                visible=True,
                global_modal=True,
                login=True,
                challenge=False,
            )
        )
        state.raw_signals.append(
            perception.RawPageSignalData(
                kind="login",
                reason="password_field",
                box=(100, 100, 400, 300),
            )
        )
    return state


def test_snapshot_mapping_preserves_epoch_safety_and_raw_blocker_signal():
    node = perception.AxNodeData(
        ref_id=42,
        role="button",
        name="Background",
        box=(10, 20, 100, 40),
        snapshot_id="snap-7",
        epoch=7,
        visible=True,
        occluded=True,
        in_viewport=True,
        disabled=False,
        actionable=True,
        modal_depth=0,
        source_channels=[perception.CH_AX_TREE, perception.CH_DOM_SUMMARY],
    )
    mapped = server._snapshot_to_proto(
        perception.SnapshotData(
            nodes=[node],
            screenshot_png=b"png",
            dpr=2.0,
            dom_summary='[ref=42] button="Background"',
            page_state=_ready_state(blocked=True),
        )
    )

    assert mapped.page_state.snapshot_id == "snap-7"
    assert mapped.page_state.epoch == 7
    assert mapped.page_state.status == pb.PAGE_STATE_STATUS_READY
    assert mapped.page_state.blocked is False
    assert mapped.page_state.primary_reason == ""
    assert mapped.page_state.blockers[0].kind == pb.BLOCKER_KIND_LOGIN_REQUIRED
    assert mapped.page_state.blockers[0].blocking is False
    assert mapped.page_state.candidates.blocked == 1
    assert mapped.ax_tree[0].ref.snapshot_id == "snap-7"
    assert mapped.ax_tree[0].candidate_safety == pb.CANDIDATE_SAFETY_BLOCKED
    assert pb.CANDIDATE_EXCLUSION_REASON_OCCLUDED in mapped.ax_tree[0].exclusion_reasons
    assert mapped.screenshot.snapshot_id == "snap-7"
    assert getattr(mapped.page_state.modals[0], "global") is True


def test_extraction_mapping_returns_real_data_diagnostics_and_provenance():
    result = perception.ExtractionResult(
        data={"price": 12.5},
        status=perception.EXTRACTION_PARTIAL,
        diagnostics=[
            perception.ExtractionDiagnosticData(
                code=perception.DIAG_REQUIRED_FIELD_MISSING,
                field_path="$.title",
                message="required value missing",
            )
        ],
        provenance=[
            perception.FieldProvenanceData(
                field_path="$.price",
                source_locator=".price",
                ref_id=9,
                source_channel=perception.CH_DOM_SUMMARY,
                source_kind=perception.SOURCE_TEXT,
                attribute="",
                conversion="number",
                snapshot_id="snap-7",
                epoch=7,
            )
        ],
        page_state=_ready_state(),
    )

    mapped = server._extraction_to_proto(result)

    assert json.loads(mapped.data.json) == {"price": 12.5}
    assert mapped.status == pb.EXTRACTION_STATUS_PARTIAL
    assert mapped.diagnostics[0].code == pb.EXTRACTION_DIAGNOSTIC_CODE_REQUIRED_FIELD_MISSING
    assert mapped.provenance[0].ref.snapshot_id == "snap-7"
    assert mapped.provenance[0].source_kind == pb.EXTRACTION_SOURCE_KIND_TEXT
    assert mapped.page_state.status == pb.PAGE_STATE_STATUS_READY


def test_document_replacement_maps_to_conflict_not_final_blocker():
    state = _ready_state()
    state.status = perception.PAGE_UNSTABLE
    state.degraded = True
    state.raw_signals.append(
        perception.RawPageSignalData(
            kind="document_replaced",
            reason="document_replaced_during_capture",
            evidence_channels=(perception.CH_AX_TREE, perception.CH_DOM_SUMMARY),
        )
    )

    mapped = server._page_state_to_proto(state)

    assert mapped.status == pb.PAGE_STATE_STATUS_UNSTABLE
    assert mapped.degraded is True
    assert mapped.blocked is False
    assert not mapped.blockers
    assert mapped.conflicts[0].kind == pb.PAGE_CONFLICT_KIND_DOCUMENT_REPLACED


def test_failed_extraction_maps_json_null_instead_of_schema_echo():
    result = perception.ExtractionResult(
        data=None,
        status=perception.EXTRACTION_FAILED,
        diagnostics=[
            perception.ExtractionDiagnosticData(
                code=perception.DIAG_SCHEMA_UNSUPPORTED,
                field_path="$",
                message="unsupported",
            )
        ],
        page_state=_ready_state(),
    )

    mapped = server._extraction_to_proto(result)

    assert mapped.data.json == "null"
    assert mapped.status == pb.EXTRACTION_STATUS_FAILED
    assert mapped.diagnostics[0].code == pb.EXTRACTION_DIAGNOSTIC_CODE_SCHEMA_UNSUPPORTED
