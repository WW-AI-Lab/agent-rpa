// roundtrip_contract_test.go 是任务 6.3 的 contract 测试：以外部测试包
// （locator_test）消费 contracttest 向量，证明向量对包外消费方
// （multimodal-sensing / self-heal-tiered 的契约测试）可用，
// 且映射实现与语义单源逐字段一致。
package locator_test

import (
	"errors"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator/contracttest"
)

// TestVectorProtoRoundTrip 遍历全部 proto 向量：
// skillpkg → proto 三元组逐字段等于期望，再逆映射逐字段还原（含边界 rank 0/1）。
func TestVectorProtoRoundTrip(t *testing.T) {
	for _, v := range contracttest.ProtoVectors {
		t.Run(v.Name, func(t *testing.T) {
			pl, err := locator.ToProtoLocator(v.In)
			if err != nil {
				t.Fatalf("ToProtoLocator(%+v) 失败: %v", v.In, err)
			}
			if pl.GetModality() != v.WantModality {
				t.Errorf("modality = %v, want %v", pl.GetModality(), v.WantModality)
			}
			if pl.GetValue() != v.WantValue {
				t.Errorf("value = %q, want %q", pl.GetValue(), v.WantValue)
			}
			if pl.GetConfidence() != v.WantConfidence {
				t.Errorf("confidence = %v, want %v", pl.GetConfidence(), v.WantConfidence)
			}

			got, err := locator.FromProtoLocator(pl)
			if err != nil {
				t.Fatalf("FromProtoLocator 失败: %v", err)
			}
			if got != v.WantRoundTrip {
				t.Errorf("往返 = %+v, want %+v", got, v.WantRoundTrip)
			}
		})
	}
}

// TestVectorCognitionRoundTrip 遍历全部 cognition 向量：
// skillpkg → StrategyCandidate 逐字段等于期望，归一化还原等于期望
// （含 rank=0 触发梯度先验缺省的既定语义）。
func TestVectorCognitionRoundTrip(t *testing.T) {
	for _, v := range contracttest.CognitionVectors {
		t.Run(v.Name, func(t *testing.T) {
			sc, err := locator.ToStrategyCandidate(v.In)
			if err != nil {
				t.Fatalf("ToStrategyCandidate(%+v) 失败: %v", v.In, err)
			}
			if sc != v.WantCandidate {
				t.Errorf("candidate = %+v, want %+v", sc, v.WantCandidate)
			}

			out, report, err := locator.NormalizeCandidates([]locator.StrategyCandidate{sc})
			if err != nil {
				t.Fatalf("NormalizeCandidates 失败: %v", err)
			}
			if len(report.Rejected) != 0 {
				t.Fatalf("意外剔除: %+v", report.Rejected)
			}
			if len(out) != 1 {
				t.Fatalf("产出数 = %d, want 1", len(out))
			}
			if out[0] != v.WantRoundTrip {
				t.Errorf("往返 = %+v, want %+v", out[0], v.WantRoundTrip)
			}
		})
	}
}

// TestVectorInvalidProto 遍历 proto 逆向非法向量，按类别断言结构化错误。
func TestVectorInvalidProto(t *testing.T) {
	for _, v := range contracttest.InvalidProtoVectors {
		t.Run(v.Name, func(t *testing.T) {
			_, err := locator.FromProtoLocator(&browsernode.Locator{
				Modality:   browsernode.LocatorModality(v.Modality),
				Value:      v.Value,
				Confidence: v.Confidence,
			})
			if err == nil {
				t.Fatal("期望错误，得到 nil")
			}
			switch v.WantError {
			case contracttest.ErrInvalidModality:
				var me *locator.InvalidModalityError
				if !errors.As(err, &me) {
					t.Errorf("err = %v, want *InvalidModalityError", err)
				} else if me.Modality != v.Modality {
					t.Errorf("Modality = %d, want %d", me.Modality, v.Modality)
				}
			case contracttest.ErrConfidence:
				var ce *locator.ConfidenceError
				if !errors.As(err, &ce) {
					t.Errorf("err = %v, want *ConfidenceError", err)
				}
			default:
				t.Fatalf("向量携带未预期错误类别 %q", v.WantError)
			}
		})
	}
}

// TestVectorInvalidLocator 遍历 skillpkg 正向非法向量，按类别断言结构化错误。
func TestVectorInvalidLocator(t *testing.T) {
	for _, v := range contracttest.InvalidLocatorVectors {
		t.Run(v.Name, func(t *testing.T) {
			_, err := locator.ToProtoLocator(v.In)
			if err == nil {
				t.Fatal("期望错误，得到 nil")
			}
			switch v.WantError {
			case contracttest.ErrConfidence:
				var ce *locator.ConfidenceError
				if !errors.As(err, &ce) {
					t.Errorf("err = %v, want *ConfidenceError", err)
				}
			case contracttest.ErrPrefixConflict:
				var pe *locator.PrefixConflictError
				if !errors.As(err, &pe) {
					t.Errorf("err = %v, want *PrefixConflictError", err)
				} else if pe.Value != v.In.Value {
					t.Errorf("Value = %q, want %q", pe.Value, v.In.Value)
				}
			default:
				t.Fatalf("向量携带未预期错误类别 %q", v.WantError)
			}
		})
	}
}

// TestVectorInvalidStrategy 遍历归一化非法向量：单候选束全部剔除
// 返回 *EmptyBundleError，报告携带原始 strategy、位置与稳定原因前缀。
func TestVectorInvalidStrategy(t *testing.T) {
	for _, v := range contracttest.InvalidStrategyVectors {
		t.Run(v.Name, func(t *testing.T) {
			out, report, err := locator.NormalizeCandidates([]locator.StrategyCandidate{v.In})
			var ee *locator.EmptyBundleError
			if !errors.As(err, &ee) {
				t.Fatalf("err = %v, want *EmptyBundleError", err)
			}
			if out != nil {
				t.Errorf("产出应为 nil, got %+v", out)
			}
			if len(report.Rejected) != 1 {
				t.Fatalf("剔除数 = %d, want 1", len(report.Rejected))
			}
			rej := report.Rejected[0]
			if rej.Index != 0 || rej.Strategy != v.In.Strategy || rej.Value != v.In.Value {
				t.Errorf("报告缺失原始值或位置: %+v", rej)
			}
			if !strings.HasPrefix(rej.Reason, v.WantReasonPrefix) {
				t.Errorf("Reason = %q, want 前缀 %q", rej.Reason, v.WantReasonPrefix)
			}
		})
	}
}

// TestVectorAliases 遍历别名向量：含大小写/空白变体的 strategy 归一到期望 kind。
func TestVectorAliases(t *testing.T) {
	for _, v := range contracttest.AliasVectors {
		t.Run(v.Name, func(t *testing.T) {
			out, report, err := locator.NormalizeCandidates([]locator.StrategyCandidate{
				{Strategy: v.Strategy, Value: "v", Confidence: 0.5},
			})
			if err != nil {
				t.Fatalf("NormalizeCandidates(%q) 失败: %v", v.Strategy, err)
			}
			if len(report.Rejected) != 0 || len(out) != 1 {
				t.Fatalf("产出/剔除异常: out=%+v rejected=%+v", out, report.Rejected)
			}
			if out[0].Kind != v.WantKind {
				t.Errorf("strategy %q 归一为 %s, want %s", v.Strategy, out[0].Kind, v.WantKind)
			}
		})
	}
}
