package locator_test

// RebuildIndex 与一致性校验测试（任务 3.4 + 6.4，spec「技能包真理源与索引
// 可重建」、design D5）。期望行集直接从版本文档解析（rbExpectedRows），
// 与实现共享"文档是唯一真理源"的语义；漂移注入与行级断言经测试自持的
// 裸 SQL 连接完成。辅助符号带 rb 前缀。

import (
	"context"
	"database/sql"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// rbRow 是索引行身份（rank 之外全部列）；rank 作 map 值便于逐行比对。
type rbRow struct {
	SkillRef, Version, NodeID, Kind, Value string
}

type rbEnv struct {
	*storeEnv
	raw  *sql.DB
	docs [][]byte // 已注册并入索引的全部版本文档
}

// rbSetup 注册两个技能（其一含 1.1.1 → 1.1.2 两个版本）并全部入索引，
// 满足 6.4「注册多技能多版本」前置。
func rbSetup(t *testing.T) *rbEnv {
	t.Helper()
	env := storeNewEnv(t)
	docs := [][]byte{
		storeLoadFullFeatured(t),   // skill1 1.1.1
		storePatchRankVariant(t),   // skill1 1.1.2（n2 ax rank 0.9 → 0.95）
		storeSecondSkillVariant(t), // skill2 1.1.1
	}
	for _, doc := range docs {
		storeRegisterAndIndex(t, env, doc)
	}
	return &rbEnv{storeEnv: env, raw: storeOpenRaw(t, env.dsn), docs: docs}
}

// rbExpectedRows 从版本文档计算期望索引行集：交互节点的 target_locators。
func rbExpectedRows(t *testing.T, docs [][]byte) map[rbRow]float64 {
	t.Helper()
	rows := map[rbRow]float64{}
	for _, doc := range docs {
		pkg, err := skillpkg.Parse(doc)
		if err != nil {
			t.Fatalf("parse doc: %v", err)
		}
		for nodeID, node := range pkg.ActionGraph.Nodes {
			if !skillpkg.InteractiveNodeTypes[node.Type] {
				continue
			}
			for _, loc := range node.TargetLocators {
				rows[rbRow{
					SkillRef: pkg.Manifest.SkillRef,
					Version:  pkg.Manifest.Version,
					NodeID:   nodeID,
					Kind:     string(loc.Kind),
					Value:    loc.Value,
				}] = loc.Rank
			}
		}
	}
	return rows
}

func rbActualRows(t *testing.T, raw *sql.DB) map[rbRow]float64 {
	t.Helper()
	rows, err := raw.Query(`SELECT skill_ref, version, node_id, kind, value, rank FROM locator_index`)
	if err != nil {
		t.Fatalf("query locator_index: %v", err)
	}
	defer rows.Close()

	out := map[rbRow]float64{}
	for rows.Next() {
		var (
			r    rbRow
			rank float64
		)
		if err := rows.Scan(&r.SkillRef, &r.Version, &r.NodeID, &r.Kind, &r.Value, &rank); err != nil {
			t.Fatalf("scan locator_index: %v", err)
		}
		out[r] = rank
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate locator_index: %v", err)
	}
	return out
}

func rbStatsRows(t *testing.T, raw *sql.DB) map[rbRow]string {
	t.Helper()
	rows, err := raw.Query(`SELECT skill_ref, node_id, kind, value, window FROM locator_stats`)
	if err != nil {
		t.Fatalf("query locator_stats: %v", err)
	}
	defer rows.Close()

	out := map[rbRow]string{}
	for rows.Next() {
		var (
			r      rbRow // Version 留空：统计身份不含 version
			window string
		)
		if err := rows.Scan(&r.SkillRef, &r.NodeID, &r.Kind, &r.Value, &window); err != nil {
			t.Fatalf("scan locator_stats: %v", err)
		}
		out[r] = window
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate locator_stats: %v", err)
	}
	return out
}

func rbAssertConsistent(t *testing.T, env *rbEnv) {
	t.Helper()
	report, err := env.store.CheckConsistency(context.Background())
	if err != nil {
		t.Fatalf("CheckConsistency: %v", err)
	}
	if !report.Consistent() {
		t.Errorf("CheckConsistency: want 零漂移, got %+v", report.Drifts)
	}
}

// TestRebuildIndexAfterDeletion 覆盖 spec「索引删除后全量重建一致」scenario
// （任务 6.4）：DELETE 全表 → RebuildIndex → 索引行与全部版本文档的
// 交互节点 target_locators 逐行一致。
func TestRebuildIndexAfterDeletion(t *testing.T) {
	env := rbSetup(t)
	if _, err := env.raw.Exec(`DELETE FROM locator_index`); err != nil {
		t.Fatalf("delete locator_index: %v", err)
	}

	if err := env.store.RebuildIndex(context.Background()); err != nil {
		t.Fatalf("RebuildIndex: %v", err)
	}

	got, want := rbActualRows(t, env.raw), rbExpectedRows(t, env.docs)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rebuilt index = %+v,\nwant %+v", got, want)
	}
	rbAssertConsistent(t, env)
}

// TestRebuildIndexPreservesStats 覆盖 spec「重建保留统计」scenario：
// 已有窗口统计的身份在 RebuildIndex 前后计数原样（重建绝不触 locator_stats）。
func TestRebuildIndexPreservesStats(t *testing.T) {
	env := rbSetup(t)
	ctx := context.Background()

	id := locator.LocatorIdentity{
		SkillRef: storeSkillRef1,
		NodeID:   "n4",
		Kind:     skillpkg.LocatorCSS,
		Value:    "button[type=submit]",
	}
	for i := 0; i < 4; i++ {
		if err := env.store.RecordHit(ctx, id); err != nil {
			t.Fatalf("RecordHit: %v", err)
		}
	}
	if err := env.store.RecordMiss(ctx, id); err != nil {
		t.Fatalf("RecordMiss: %v", err)
	}

	before := rbStatsRows(t, env.raw)
	if err := env.store.RebuildIndex(ctx); err != nil {
		t.Fatalf("RebuildIndex: %v", err)
	}
	after := rbStatsRows(t, env.raw)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("locator_stats 在重建后改变:\nbefore %+v\nafter  %+v", before, after)
	}

	if got, want := storeStatsOf(t, env.storeEnv, id), (locator.Stats{Hits: 4, Attempts: 5}); got != want {
		t.Errorf("Stats after rebuild = %+v, want %+v", got, want)
	}
}

// TestConsistencyRankDriftDocumentWins 覆盖 spec「漂移时以技能包为准」
// scenario：篡改索引行 rank → 校验判定 rank_mismatch → 重建后恢复文档值。
func TestConsistencyRankDriftDocumentWins(t *testing.T) {
	env := rbSetup(t)
	ctx := context.Background()
	rbAssertConsistent(t, env)

	tampered := rbRow{
		SkillRef: storeSkillRef1, Version: "1.1.1", NodeID: "n2",
		Kind: "ax", Value: "role=textbox,name~=用户名",
	}
	if _, err := env.raw.Exec(
		`UPDATE locator_index SET rank = 0.11
		 WHERE skill_ref = ? AND version = ? AND node_id = ? AND kind = ? AND value = ?`,
		tampered.SkillRef, tampered.Version, tampered.NodeID, tampered.Kind, tampered.Value); err != nil {
		t.Fatalf("tamper rank: %v", err)
	}

	report, err := env.store.CheckConsistency(ctx)
	if err != nil {
		t.Fatalf("CheckConsistency: %v", err)
	}
	want := []locator.DriftEntry{{
		SkillRef: tampered.SkillRef, Version: tampered.Version, NodeID: tampered.NodeID,
		Kind: skillpkg.LocatorAX, Value: tampered.Value,
		IndexRank: 0.11, DocumentRank: 0.9, Reason: locator.DriftRankMismatch,
	}}
	if !reflect.DeepEqual(report.Drifts, want) {
		t.Errorf("Drifts = %+v, want %+v", report.Drifts, want)
	}

	if err := env.store.RebuildIndex(ctx); err != nil {
		t.Fatalf("RebuildIndex: %v", err)
	}
	if got := rbActualRows(t, env.raw)[tampered]; got != 0.9 {
		t.Errorf("rank after rebuild = %v, want 文档值 0.9", got)
	}
	rbAssertConsistent(t, env)
}

// TestConsistencyExtraRowDetected 覆盖漂移注入之多余行：文档没有的索引行
// 被判定 extra_row，重建后消失。
func TestConsistencyExtraRowDetected(t *testing.T) {
	env := rbSetup(t)
	ctx := context.Background()

	ghost := rbRow{SkillRef: storeSkillRef1, Version: "1.1.1", NodeID: "ghost", Kind: "css", Value: "div.ghost"}
	if _, err := env.raw.Exec(
		`INSERT INTO locator_index (skill_ref, version, node_id, kind, value, rank)
		 VALUES (?, ?, ?, ?, ?, 0.5)`,
		ghost.SkillRef, ghost.Version, ghost.NodeID, ghost.Kind, ghost.Value); err != nil {
		t.Fatalf("inject extra row: %v", err)
	}

	report, err := env.store.CheckConsistency(ctx)
	if err != nil {
		t.Fatalf("CheckConsistency: %v", err)
	}
	want := []locator.DriftEntry{{
		SkillRef: ghost.SkillRef, Version: ghost.Version, NodeID: ghost.NodeID,
		Kind: skillpkg.LocatorCSS, Value: ghost.Value,
		IndexRank: 0.5, Reason: locator.DriftExtraRow,
	}}
	if !reflect.DeepEqual(report.Drifts, want) {
		t.Errorf("Drifts = %+v, want %+v", report.Drifts, want)
	}

	if err := env.store.RebuildIndex(ctx); err != nil {
		t.Fatalf("RebuildIndex: %v", err)
	}
	if _, exists := rbActualRows(t, env.raw)[ghost]; exists {
		t.Error("extra row 在重建后仍存在")
	}
	rbAssertConsistent(t, env)
}

// TestConsistencyMissingRowDetected 覆盖漂移注入之缺失行：文档要求但索引
// 缺失的行被判定 missing_row，重建后补齐。
func TestConsistencyMissingRowDetected(t *testing.T) {
	env := rbSetup(t)
	ctx := context.Background()

	missing := rbRow{
		SkillRef: storeSkillRef2, Version: "1.1.1", NodeID: "n6",
		Kind: "css", Value: "button[type=submit]",
	}
	if _, err := env.raw.Exec(
		`DELETE FROM locator_index
		 WHERE skill_ref = ? AND version = ? AND node_id = ? AND kind = ? AND value = ?`,
		missing.SkillRef, missing.Version, missing.NodeID, missing.Kind, missing.Value); err != nil {
		t.Fatalf("delete row: %v", err)
	}

	report, err := env.store.CheckConsistency(ctx)
	if err != nil {
		t.Fatalf("CheckConsistency: %v", err)
	}
	want := []locator.DriftEntry{{
		SkillRef: missing.SkillRef, Version: missing.Version, NodeID: missing.NodeID,
		Kind: skillpkg.LocatorCSS, Value: missing.Value,
		DocumentRank: 0.5, Reason: locator.DriftMissingRow,
	}}
	if !reflect.DeepEqual(report.Drifts, want) {
		t.Errorf("Drifts = %+v, want %+v", report.Drifts, want)
	}

	if err := env.store.RebuildIndex(ctx); err != nil {
		t.Fatalf("RebuildIndex: %v", err)
	}
	if got := rbActualRows(t, env.raw)[missing]; got != 0.5 {
		t.Errorf("missing row 重建后 rank = %v, want 0.5", got)
	}
	rbAssertConsistent(t, env)
}
