// pipeline.go 实现结晶流水线骨架（explore-record-crystallize 任务 4.1）：
// 固定顺序 ① 去噪 → ② 参数化 → ③ 定位器生成 → ④ 断言与抽取固化，
// 后一步以前一步产物为输入（spec「确定性四步结晶流水线」）。
// 默认路径完全确定性：无随机、无时钟、无 map 迭代序依赖（凡需遍历 map
// 产出序列处均先排序），encoding/json 对 map 按 key 排序序列化，
// 因此同一轨迹多次结晶产出字节级相等的 Doc。
// 产物一律经 pkg/skillpkg validator 后返回（design D5：不自造格式、不绕过校验）。
package crystallizer

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Pipeline 是四步确定性结晶流水线。对单条轨迹是纯函数式处理，
// 无跨 Run 共享可变状态（design：多 Run 并发时结晶天然隔离）。
type Pipeline struct {
	opts Options
}

// New 构造流水线。opts 零值即"无认知驱动"的确定性默认路径（I-6）。
func New(opts Options) *Pipeline { return &Pipeline{opts: opts} }

// Crystallize 把一条录制轨迹结晶为通过 skill-package 校验的 draft 技能包。
// 错误面全部结构化：*EmptyTraceError（去噪后无可结晶步骤）、
// *InsufficientLocatorsError（交互步定位器不足，需补采）、
// *ValidationError（产物未过 validator——不产出非法包）。
func (p *Pipeline) Crystallize(ctx context.Context, meta recorder.TraceMeta, entries []recorder.Entry) (*Result, error) {
	kept, err := denoise(entries)
	if err != nil {
		return nil, err
	}
	// 节点 id 在去噪后立即定稿：参数化的 ${steps.<id>.out.*} 引用与
	// 辅助断言的 Target 匹配都依赖它。
	nodeIDs := assignNodeIDs(kept)
	plan := parameterize(kept, nodeIDs)
	locs, err := generateLocators(kept)
	if err != nil {
		return nil, err
	}

	// 可选认知辅助只优化命名与断言补全；失败/未配置即零采纳走默认（I-6）。
	adoption := p.assist(ctx, meta, plan, nodeIDs)

	pkg := buildPackage(meta, kept, nodeIDs, plan, locs, adoption)
	doc, err := json.Marshal(pkg)
	if err != nil {
		return nil, fmt.Errorf("crystallizer: 序列化技能包失败: %w", err)
	}
	validated, report := skillpkg.Validate(doc)
	if !report.Valid() {
		return nil, &ValidationError{Report: report}
	}
	return &Result{
		SkillRef:   pkg.Manifest.SkillRef,
		Version:    pkg.Manifest.Version,
		Doc:        doc,
		Package:    validated,
		AssistUsed: adoption.used,
	}, nil
}
