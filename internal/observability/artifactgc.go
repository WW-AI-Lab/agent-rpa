// artifactgc.go 实现 artifact 治理（tasks 5.5，spec「artifact 治理」，design
// D11）：接管 multimodal-sensing 让渡的配额/保留期/清理。URI 契约
// artifact://run_<id>/step<N>.png 与本地文件布局 baseDir/run_<id>/step<N>.png
// 冻结不可改——治理只删除到期文件，不迁移、不改名，multimodal-sensing 与
// 适配器按原 URI 继续回读未清理的 artifact。
//
// 清理保护（spec：MUST NOT 删除仍被引用的 artifact）：非终态 Run 或有
// pending 审批点的 Run 一律保护；Run 状态查询失败也按保护处理——治理是
// 尽力回收，误删不可逆而少删只是晚一点回收。
package observability

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// RunStateView 提供清理判定所需的 Run 状态视角（依赖注入：测试用 fake，
// 装配层接 runmodel）。
type RunStateView interface {
	// IsTerminal 报告 Run 是否已到终态（Succeeded/Failed/Rejected）。
	IsTerminal(ctx context.Context, runID string) (bool, error)
	// HasPendingEscalation 报告 Run 是否存在未处置（pending）审批点。
	HasPendingEscalation(ctx context.Context, runID string) (bool, error)
}

// NewRunModelStateView 用 runmodel.Store 实现 RunStateView（装配层用）。
func NewRunModelStateView(store runmodel.Store) RunStateView {
	return &runModelStateView{store: store}
}

type runModelStateView struct {
	store runmodel.Store
}

func (v *runModelStateView) IsTerminal(ctx context.Context, runID string) (bool, error) {
	run, err := v.store.GetRun(ctx, runID)
	if err != nil {
		return false, err
	}
	return run.Status.Terminal(), nil
}

func (v *runModelStateView) HasPendingEscalation(ctx context.Context, runID string) (bool, error) {
	escs, err := v.store.ListEscalations(ctx, runmodel.EscalationFilter{
		RunID:       runID,
		Disposition: runmodel.DispositionPending,
	})
	if err != nil {
		return false, err
	}
	return len(escs) > 0, nil
}

// stepFileRe 与 sensing 侧的产出形态一致：治理只统计/删除契约内的
// artifact 文件，run 目录中的未知文件不计配额也不删除。
var stepFileRe = regexp.MustCompile(`^step[0-9]+\.png$`)

// SweepReport 是一次清理的结果汇总。
type SweepReport struct {
	DeletedRuns    []string
	FreedBytes     int64
	FreedFiles     int
	RemainingBytes int64
	RemainingFiles int
}

// ArtifactGC 是 artifact 清理器：保留期 + 配额两级策略。
type ArtifactGC struct {
	baseDir string
	view    RunStateView
	opts    Options
}

// NewArtifactGC 构造清理器。baseDir 与 sensing.NewArtifactStore 的根目录
// 一致（同一文件布局的两个视角：sensing 写、治理删）。
func NewArtifactGC(baseDir string, view RunStateView, opts Options) *ArtifactGC {
	return &ArtifactGC{baseDir: baseDir, view: view, opts: opts.normalized()}
}

// runArtifacts 是单个 run 目录的扫描汇总。
type runArtifacts struct {
	runID  string
	dir    string
	files  []string
	bytes  int64
	newest time.Time
}

// Sweep 执行一轮清理：
//  1. 保留期：终态且无 pending 审批点的 Run，其 artifacts 超龄（按最新
//     文件修改时刻）即整目录删除；
//  2. 配额：清理后总量仍超配额（总字节/总数），从最老的可清理 Run 起
//     继续回收，直到达标或只剩受保护 Run（受保护的宁超配额不删）。
func (gc *ArtifactGC) Sweep(ctx context.Context, now time.Time) (*SweepReport, error) {
	runs, err := gc.scan()
	if err != nil {
		return nil, err
	}

	report := &SweepReport{}
	var kept []runArtifacts
	for _, ra := range runs {
		if gc.protected(ctx, ra.runID) {
			kept = append(kept, ra)
			continue
		}
		if now.Sub(ra.newest) > gc.opts.ArtifactRetention {
			if err := gc.deleteRun(ra, report); err != nil {
				return report, err
			}
			continue
		}
		kept = append(kept, ra)
	}

	// 配额回收从最老的 Run 起：越老的 artifact 复查价值越低。
	sort.Slice(kept, func(i, j int) bool { return kept[i].newest.Before(kept[j].newest) })
	var remaining []runArtifacts
	totalBytes, totalFiles := int64(0), 0
	for _, ra := range kept {
		totalBytes += ra.bytes
		totalFiles += len(ra.files)
	}
	for _, ra := range kept {
		over := totalBytes > gc.opts.ArtifactMaxTotalBytes || totalFiles > gc.opts.ArtifactMaxTotalFiles
		if !over {
			remaining = append(remaining, ra)
			continue
		}
		if gc.protected(ctx, ra.runID) {
			remaining = append(remaining, ra)
			continue
		}
		if err := gc.deleteRun(ra, report); err != nil {
			return report, err
		}
		totalBytes -= ra.bytes
		totalFiles -= len(ra.files)
	}

	for _, ra := range remaining {
		report.RemainingBytes += ra.bytes
		report.RemainingFiles += len(ra.files)
	}
	return report, nil
}

// protected 报告某 Run 的 artifacts 是否受清理保护。状态未知（查询出错，
// 含 Run 记录缺失的孤儿目录）按保护处理。
func (gc *ArtifactGC) protected(ctx context.Context, runID string) bool {
	terminal, err := gc.view.IsTerminal(ctx, runID)
	if err != nil || !terminal {
		return true
	}
	pending, err := gc.view.HasPendingEscalation(ctx, runID)
	if err != nil || pending {
		return true
	}
	return false
}

// scan 枚举 baseDir 下全部 run_<id> 目录及其契约内 artifact 文件。
func (gc *ArtifactGC) scan() ([]runArtifacts, error) {
	entries, err := os.ReadDir(gc.baseDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("observability: 扫描 artifact 根目录: %w", err)
	}

	var runs []runArtifacts
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		runID, ok := strings.CutPrefix(entry.Name(), "run_")
		if !ok || runID == "" {
			continue
		}
		ra := runArtifacts{runID: runID, dir: filepath.Join(gc.baseDir, entry.Name())}
		files, err := os.ReadDir(ra.dir)
		if err != nil {
			return nil, fmt.Errorf("observability: 扫描 run 目录 %s: %w", entry.Name(), err)
		}
		for _, f := range files {
			if f.IsDir() || !stepFileRe.MatchString(f.Name()) {
				continue
			}
			info, err := f.Info()
			if err != nil {
				return nil, fmt.Errorf("observability: 读取 artifact 元数据: %w", err)
			}
			ra.files = append(ra.files, filepath.Join(ra.dir, f.Name()))
			ra.bytes += info.Size()
			if info.ModTime().After(ra.newest) {
				ra.newest = info.ModTime()
			}
		}
		if len(ra.files) > 0 {
			runs = append(runs, ra)
		}
	}
	return runs, nil
}

// deleteRun 删除一个 Run 的全部契约内 artifact 文件；目录空了顺带移除
// （非空说明有契约外文件，保留不动）。
func (gc *ArtifactGC) deleteRun(ra runArtifacts, report *SweepReport) error {
	for _, path := range ra.files {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("observability: 删除 artifact %s: %w", path, err)
		}
	}
	// 忽略删除目录的错误：目录非空（契约外文件）时保留是预期行为。
	_ = os.Remove(ra.dir)
	report.DeletedRuns = append(report.DeletedRuns, ra.runID)
	report.FreedBytes += ra.bytes
	report.FreedFiles += len(ra.files)
	return nil
}
