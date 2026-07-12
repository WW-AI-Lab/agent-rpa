// fingerprint_adapter.go 是 internal/transport 客户端适配层的一部分：把
// internal/fingerprint 的领域侧 FingerprintSpec 与 browsernode 生成 stub 的
// FingerprintSpec 双向转换（proto↔领域适配集中在适配层，守 I-1）。
//
// 边界（design「Boundaries and Ownership」）：internal/fingerprint 只依赖
// internal/transport/core 领域类型与标准库、绝不 import proto stub；proto 转换只发生
// 在本适配层，使"换驱动只需换适配层"这一可替换性得到结构保证。
package transport

import (
	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/fingerprint"
)

// ToProtoFingerprint 把领域 FingerprintSpec 转为 proto。仅搬运可观测指纹面派生值，
// 无任何 cookies/凭据字段（I-5，契约层已无该类字段，此处也不引入）。
func ToProtoFingerprint(fp fingerprint.FingerprintSpec) *browsernode.FingerprintSpec {
	return &browsernode.FingerprintSpec{
		OsFamily:      string(fp.OSFamily),
		UserAgent:     fp.UserAgent,
		ClientHints:   toProtoClientHints(fp.ClientHints),
		Webgl:         toProtoWebGL(fp.WebGL),
		Canvas:        toProtoCanvas(fp.Canvas),
		Audio:         toProtoAudio(fp.Audio),
		Screen:        toProtoScreen(fp.Screen),
		Fonts:         append([]string(nil), fp.Fonts...),
		Geo:           toProtoGeo(fp.Geo),
		ChromeVersion: fp.ChromeVersion,
	}
}

// FromProtoFingerprint 把 proto FingerprintSpec 逆转为领域类型。nil（未携带）返回
// 领域零值——对应"缺省=既有占位语义"的向后兼容语义。
func FromProtoFingerprint(pb *browsernode.FingerprintSpec) fingerprint.FingerprintSpec {
	if pb == nil {
		return fingerprint.FingerprintSpec{}
	}
	return fingerprint.FingerprintSpec{
		OSFamily:      fingerprint.OSFamily(pb.GetOsFamily()),
		UserAgent:     pb.GetUserAgent(),
		ClientHints:   fromProtoClientHints(pb.GetClientHints()),
		WebGL:         fromProtoWebGL(pb.GetWebgl()),
		Canvas:        fromProtoCanvas(pb.GetCanvas()),
		Audio:         fromProtoAudio(pb.GetAudio()),
		Screen:        fromProtoScreen(pb.GetScreen()),
		Fonts:         append([]string(nil), pb.GetFonts()...),
		Geo:           fromProtoGeo(pb.GetGeo()),
		ChromeVersion: pb.GetChromeVersion(),
	}
}

func toProtoClientHints(ch fingerprint.UAClientHints) *browsernode.UaClientHints {
	return &browsernode.UaClientHints{
		Platform:          ch.Platform,
		PlatformVersion:   ch.PlatformVersion,
		Architecture:      ch.Architecture,
		Bitness:           ch.Bitness,
		Model:             ch.Model,
		Mobile:            ch.Mobile,
		NavigatorPlatform: ch.NavigatorPlatform,
		Brands:            toProtoBrands(ch.Brands),
		FullVersionList:   toProtoBrands(ch.FullVersionList),
	}
}

func fromProtoClientHints(pb *browsernode.UaClientHints) fingerprint.UAClientHints {
	if pb == nil {
		return fingerprint.UAClientHints{}
	}
	return fingerprint.UAClientHints{
		Platform:          pb.GetPlatform(),
		PlatformVersion:   pb.GetPlatformVersion(),
		Architecture:      pb.GetArchitecture(),
		Bitness:           pb.GetBitness(),
		Model:             pb.GetModel(),
		Mobile:            pb.GetMobile(),
		NavigatorPlatform: pb.GetNavigatorPlatform(),
		Brands:            fromProtoBrands(pb.GetBrands()),
		FullVersionList:   fromProtoBrands(pb.GetFullVersionList()),
	}
}

func toProtoBrands(bs []fingerprint.BrandVersion) []*browsernode.UaBrandVersion {
	if len(bs) == 0 {
		return nil
	}
	out := make([]*browsernode.UaBrandVersion, len(bs))
	for i, b := range bs {
		out[i] = &browsernode.UaBrandVersion{Brand: b.Brand, Version: b.Version}
	}
	return out
}

func fromProtoBrands(pb []*browsernode.UaBrandVersion) []fingerprint.BrandVersion {
	if len(pb) == 0 {
		return nil
	}
	out := make([]fingerprint.BrandVersion, len(pb))
	for i, b := range pb {
		out[i] = fingerprint.BrandVersion{Brand: b.GetBrand(), Version: b.GetVersion()}
	}
	return out
}

func toProtoWebGL(w fingerprint.WebGLParams) *browsernode.WebglParams {
	return &browsernode.WebglParams{
		Vendor:           w.Vendor,
		Renderer:         w.Renderer,
		UnmaskedVendor:   w.UnmaskedVendor,
		UnmaskedRenderer: w.UnmaskedRenderer,
	}
}

func fromProtoWebGL(pb *browsernode.WebglParams) fingerprint.WebGLParams {
	if pb == nil {
		return fingerprint.WebGLParams{}
	}
	return fingerprint.WebGLParams{
		Vendor:           pb.GetVendor(),
		Renderer:         pb.GetRenderer(),
		UnmaskedVendor:   pb.GetUnmaskedVendor(),
		UnmaskedRenderer: pb.GetUnmaskedRenderer(),
	}
}

func toProtoCanvas(c fingerprint.CanvasNoise) *browsernode.CanvasNoiseParams {
	return &browsernode.CanvasNoiseParams{
		Seed:    c.Seed,
		OffsetR: int32(c.OffsetR),
		OffsetG: int32(c.OffsetG),
		OffsetB: int32(c.OffsetB),
	}
}

func fromProtoCanvas(pb *browsernode.CanvasNoiseParams) fingerprint.CanvasNoise {
	if pb == nil {
		return fingerprint.CanvasNoise{}
	}
	return fingerprint.CanvasNoise{
		Seed:    pb.GetSeed(),
		OffsetR: int(pb.GetOffsetR()),
		OffsetG: int(pb.GetOffsetG()),
		OffsetB: int(pb.GetOffsetB()),
	}
}

func toProtoAudio(a fingerprint.AudioNoise) *browsernode.AudioNoiseParams {
	return &browsernode.AudioNoiseParams{Seed: a.Seed, GainDelta: a.GainDelta}
}

func fromProtoAudio(pb *browsernode.AudioNoiseParams) fingerprint.AudioNoise {
	if pb == nil {
		return fingerprint.AudioNoise{}
	}
	return fingerprint.AudioNoise{Seed: pb.GetSeed(), GainDelta: pb.GetGainDelta()}
}

func toProtoScreen(s fingerprint.ScreenParams) *browsernode.ScreenParams {
	return &browsernode.ScreenParams{
		Width:            int32(s.Width),
		Height:           int32(s.Height),
		AvailWidth:       int32(s.AvailWidth),
		AvailHeight:      int32(s.AvailHeight),
		ColorDepth:       int32(s.ColorDepth),
		DevicePixelRatio: s.DevicePixelRatio,
	}
}

func fromProtoScreen(pb *browsernode.ScreenParams) fingerprint.ScreenParams {
	if pb == nil {
		return fingerprint.ScreenParams{}
	}
	return fingerprint.ScreenParams{
		Width:            int(pb.GetWidth()),
		Height:           int(pb.GetHeight()),
		AvailWidth:       int(pb.GetAvailWidth()),
		AvailHeight:      int(pb.GetAvailHeight()),
		ColorDepth:       int(pb.GetColorDepth()),
		DevicePixelRatio: pb.GetDevicePixelRatio(),
	}
}

func toProtoGeo(g fingerprint.GeoProfile) *browsernode.GeoProfile {
	return &browsernode.GeoProfile{
		Timezone: g.Timezone,
		Language: g.Language,
		Country:  g.Country,
		Source:   string(g.Source),
		Mismatch: g.Mismatch,
	}
}

func fromProtoGeo(pb *browsernode.GeoProfile) fingerprint.GeoProfile {
	if pb == nil {
		return fingerprint.GeoProfile{}
	}
	return fingerprint.GeoProfile{
		Timezone: pb.GetTimezone(),
		Language: pb.GetLanguage(),
		Country:  pb.GetCountry(),
		Source:   fingerprint.GeoSource(pb.GetSource()),
		Mismatch: pb.GetMismatch(),
	}
}
