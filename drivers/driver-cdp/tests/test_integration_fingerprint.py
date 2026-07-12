"""端到端集成：真实 headful Chrome 上消费控制面派生 FingerprintSpec 注入并自检
（fingerprint-coherence 5.5 / 7.8，对齐 SC3/SC4）。

需真实 Chrome，默认跳过（设 PRAXIS_CDP_INTEGRATION=1 运行）。覆盖：
- 携带跨面自洽 FingerprintSpec → Warming+SelfCheck 通过（coherent=true / geo_consistent=true）；
- 携带跨面矛盾 FingerprintSpec（Mac os_family/UA + Linux WebGL）→ Warming 自检拒启；
- 携带 geo.mismatch 的 FingerprintSpec → SelfCheck geo_consistent=false（交 Go 门以 GeoMismatch 拒启）。
"""

from __future__ import annotations

import os
import tempfile

import grpc
import pytest

from driver_cdp.server import serve
from driver_cdp.proto import browsernode_pb2 as pb
from driver_cdp.proto import browsernode_pb2_grpc as pb_grpc

pytestmark = pytest.mark.integration


def _mac_coherent_fp() -> pb.FingerprintSpec:
    return pb.FingerprintSpec(
        os_family="macOS",
        user_agent="Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.6478.127 Safari/537.36",
        client_hints=pb.UaClientHints(platform="macOS", navigator_platform="MacIntel"),
        webgl=pb.WebglParams(
            unmasked_vendor="Google Inc. (Apple)",
            unmasked_renderer="ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)",
        ),
        geo=pb.GeoProfile(timezone="America/Los_Angeles", language="en-US", country="US", source="baseline"),
        chrome_version="126.0.6478.127",
    )


def _cross_family_broken_fp() -> pb.FingerprintSpec:
    # os_family/UA 属 macOS（与真实宿主 UA 对齐）但 WebGL 注入 Linux renderer → 跨面矛盾。
    fp = _mac_coherent_fp()
    fp.webgl.unmasked_vendor = "Google Inc. (Mesa)"
    fp.webgl.unmasked_renderer = "ANGLE (Mesa, llvmpipe (LLVM 15.0.7, 256 bits), OpenGL 4.5)"
    return fp


@pytest.fixture()
def stub():
    tmp = tempfile.mkdtemp(prefix="praxis-fp-")
    uds = os.path.join(tmp, "d.sock")
    server, service = serve(uds)
    channel = grpc.insecure_channel(f"unix:{uds}")
    try:
        yield pb_grpc.BrowserNodeStub(channel)
    finally:
        channel.close()
        service.shutdown()
        server.stop(0).wait()


def test_coherent_fingerprint_passes_selfcheck(stub):
    launch = stub.LaunchSession(
        pb.LaunchSessionRequest(
            identity=pb.IdentitySpec(profile="mac-m4-chrome-stable", seed="identity-A"),
            tier=pb.Tier.TIER_T2,
            fingerprint=_mac_coherent_fp(),
        ),
        timeout=40,
    )
    assert launch.session.id
    report = stub.SelfCheck(pb.SelfCheckRequest(session=launch.session), timeout=20).report
    assert report.coherent is True, list(report.notes)
    assert report.geo_consistent is True


def test_cross_family_fingerprint_rejected_at_warming(stub):
    with pytest.raises(grpc.RpcError) as exc:
        stub.LaunchSession(
            pb.LaunchSessionRequest(
                identity=pb.IdentitySpec(profile="mac-m4-chrome-stable", seed="identity-B"),
                tier=pb.Tier.TIER_T2,
                fingerprint=_cross_family_broken_fp(),
            ),
            timeout=40,
        )
    assert exc.value.code() == grpc.StatusCode.FAILED_PRECONDITION


def test_geo_mismatch_reported_as_geo_inconsistent(stub):
    fp = _mac_coherent_fp()
    fp.geo.mismatch = True
    launch = stub.LaunchSession(
        pb.LaunchSessionRequest(
            identity=pb.IdentitySpec(profile="mac-m4-chrome-stable", seed="identity-C"),
            tier=pb.Tier.TIER_T2,
            fingerprint=fp,
        ),
        timeout=40,
    )
    assert launch.session.id
    report = stub.SelfCheck(pb.SelfCheckRequest(session=launch.session), timeout=20).report
    # 跨面仍自洽，但地理不可调和 → geo_consistent=false（交 Go 门以 GeoMismatch 拒启）。
    assert report.coherent is True
    assert report.geo_consistent is False
