// fakeports_test.go 是包内共享 fake（tasks 1.1 冻结，主 agent 拥有）：
// 四个并发切片（模板生成/导入校验/簿记调度/汇聚导出）复用本文件的
// fake 端口与技能文档构造器，只依赖不修改；切片私有 fake 落各自测试文件。
package batch

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ---------------------------------------------------------------------------
// 技能文档构造
// ---------------------------------------------------------------------------

// testSkillDoc 构造一个最小技能包 JSON 文档（Parse 宽松解码，无需全量
// 结构校验——fake reader 直接返回文档，不过 registry 写入口）。
func testSkillDoc(t *testing.T, skillRef, version string, inputs map[string]skillpkg.InputSpec, secrets []string, output map[string]any) []byte {
	t.Helper()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef: skillRef,
			Version:  version,
			Site:     "example.com",
			Name:     "test skill",
			Status:   skillpkg.StatusPublished,
		},
		IO: skillpkg.IO{
			Inputs:       inputs,
			Secrets:      secrets,
			OutputSchema: output,
		},
	}
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("构造技能文档失败: %v", err)
	}
	return doc
}

// searchInputs 是贯穿单测的示例技能输入（蓝图 11 §2 示例形态）：
// query:string 必填、topN:int 默认 10 带范围、category:string 枚举。
func searchInputs() map[string]skillpkg.InputSpec {
	return map[string]skillpkg.InputSpec{
		"query": {Type: "string", Required: true, Desc: "搜索关键词"},
		"topN":  {Type: "int", Default: json.Number("10"), Desc: "取前 N 条 range=1..50"},
		"category": {Type: "string", Required: false,
			Desc: "商品类目 enum=digital|home|office"},
	}
}

// ---------------------------------------------------------------------------
// fake SkillReader
// ---------------------------------------------------------------------------

type fakeSkillReader struct {
	mu       sync.Mutex
	versions map[string][]*registry.SkillVersion // skillRef → semver 升序
}

func newFakeSkillReader() *fakeSkillReader {
	return &fakeSkillReader{versions: map[string][]*registry.SkillVersion{}}
}

// add 追加一个版本（调用序即 semver 升序，与 registry.ListVersions 契约一致）。
func (f *fakeSkillReader) add(skillRef, version string, status skillpkg.Status, doc []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions[skillRef] = append(f.versions[skillRef], &registry.SkillVersion{
		SkillRef: skillRef,
		Version:  version,
		Status:   status,
		Document: doc,
	})
}

func (f *fakeSkillReader) GetSkill(_ context.Context, skillRef string) (*registry.Skill, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.versions[skillRef]) == 0 {
		return nil, registry.ErrSkillNotFound
	}
	return &registry.Skill{SkillRef: skillRef, Site: "example.com"}, nil
}

func (f *fakeSkillReader) GetVersion(_ context.Context, skillRef, version string) (*registry.SkillVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.versions[skillRef] {
		if v.Version == version {
			return v, nil
		}
	}
	return nil, registry.ErrVersionNotFound
}

func (f *fakeSkillReader) ListVersions(_ context.Context, skillRef string) ([]*registry.SkillVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*registry.SkillVersion(nil), f.versions[skillRef]...), nil
}

var _ SkillReader = (*fakeSkillReader)(nil)

// ---------------------------------------------------------------------------
// fake Enqueuer（只入队不重试：断言本包零自建重试/退避）
// ---------------------------------------------------------------------------

type fakeEnqueuer struct {
	mu    sync.Mutex
	items []WorkItem
	keys  map[string]bool
	// pending 模拟队列内未消费项（batchID → row_id 集合），对账测试可改写。
	pending map[string][]string
	// enqueueErr 非 nil 时 Enqueue 返回该错误（故障注入）。
	enqueueErr error
}

func newFakeEnqueuer() *fakeEnqueuer {
	return &fakeEnqueuer{keys: map[string]bool{}, pending: map[string][]string{}}
}

func (f *fakeEnqueuer) Enqueue(_ context.Context, item WorkItem) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enqueueErr != nil {
		return false, f.enqueueErr
	}
	if item.BusinessKey != "" {
		if f.keys[item.BusinessKey] {
			return false, nil
		}
		f.keys[item.BusinessKey] = true
	}
	f.items = append(f.items, item)
	f.pending[item.BatchID] = append(f.pending[item.BatchID], item.RowID)
	return true, nil
}

func (f *fakeEnqueuer) PendingRows(_ context.Context, batchID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pending[batchID]...), nil
}

// take 取走全部已入队项（消费模拟）。
func (f *fakeEnqueuer) take() []WorkItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.items
	f.items = nil
	for k := range f.pending {
		f.pending[k] = nil
	}
	return out
}

var _ Enqueuer = (*fakeEnqueuer)(nil)

// ---------------------------------------------------------------------------
// fake RunReader
// ---------------------------------------------------------------------------

type fakeRunReader struct {
	mu    sync.Mutex
	runs  map[string]*runmodel.Run
	heals map[string][]*runmodel.HealEvent
}

func newFakeRunReader() *fakeRunReader {
	return &fakeRunReader{runs: map[string]*runmodel.Run{}, heals: map[string][]*runmodel.HealEvent{}}
}

func (f *fakeRunReader) putRun(run *runmodel.Run) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[run.RunID] = run
}

func (f *fakeRunReader) putHeal(ev *runmodel.HealEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heals[ev.RunID] = append(f.heals[ev.RunID], ev)
}

func (f *fakeRunReader) GetRun(_ context.Context, runID string) (*runmodel.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[runID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", runmodel.ErrRunNotFound, runID)
	}
	return run, nil
}

func (f *fakeRunReader) ListHealEvents(_ context.Context, runID string) ([]*runmodel.HealEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*runmodel.HealEvent(nil), f.heals[runID]...), nil
}

var _ RunReader = (*fakeRunReader)(nil)
