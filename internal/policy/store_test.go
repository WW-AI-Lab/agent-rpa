package policy

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

func openTestStore(t *testing.T) Store {
	t.Helper()
	store, err := OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// TestSitePolicyReadByDomain 覆盖 spec「按域读取站点策略」：
// 全字段写入后按 domain 精确查回一致，覆盖写生效。
func TestSitePolicyReadByDomain(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	want := &SitePolicy{
		Domain:         "ecom-x.example",
		RatePerSec:     2.5,
		MaxConcurrency: 3,
		ForbiddenZones: []string{"/admin", "/checkout/refund/*"},
		AllowHighRisk:  true,
		BudgetTokens:   50_000,
	}
	if err := store.Upsert(ctx, want); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	got, err := store.Get(ctx, "ecom-x.example")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Domain != want.Domain || got.RatePerSec != want.RatePerSec ||
		got.MaxConcurrency != want.MaxConcurrency ||
		got.AllowHighRisk != want.AllowHighRisk ||
		got.BudgetTokens != want.BudgetTokens {
		t.Fatalf("回查不一致: got %+v want %+v", got, want)
	}
	if len(got.ForbiddenZones) != 2 || got.ForbiddenZones[0] != "/admin" ||
		got.ForbiddenZones[1] != "/checkout/refund/*" {
		t.Fatalf("forbidden_zones 回查不一致: %v", got.ForbiddenZones)
	}

	// 覆盖写：同 domain 再写入应替换而非报错/累积。
	want.MaxConcurrency = 5
	want.AllowHighRisk = false
	if err := store.Upsert(ctx, want); err != nil {
		t.Fatalf("Upsert 覆盖写: %v", err)
	}
	got, err = store.Get(ctx, "ecom-x.example")
	if err != nil {
		t.Fatalf("Get after upsert: %v", err)
	}
	if got.MaxConcurrency != 5 || got.AllowHighRisk {
		t.Fatalf("覆盖写未生效: %+v", got)
	}

	ps, err := store.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(ps) != 1 || ps[0].Domain != "ecom-x.example" {
		t.Fatalf("List 结果不符: %+v", ps)
	}
}

// TestNoExplicitPolicyConservativeDefault 覆盖 spec「无显式策略走保守默认」：
// 未配置域经 Resolve 得到内置保守默认（保守速率/并发、默认禁止高风险）。
func TestNoExplicitPolicyConservativeDefault(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.Get(ctx, "unknown.example"); !errors.Is(err, ErrPolicyNotFound) {
		t.Fatalf("未配置域 Get 应返回 ErrPolicyNotFound，got %v", err)
	}

	eng := NewEngine(store, nil)
	pol, err := eng.Resolve(ctx, "unknown.example")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if pol.Domain != "unknown.example" {
		t.Fatalf("默认策略 domain = %q", pol.Domain)
	}
	if pol.MaxConcurrency != DefaultMaxConcurrency || pol.RatePerSec != DefaultRatePerSec {
		t.Fatalf("默认速率/并发不保守: %+v", pol)
	}
	if pol.AllowHighRisk {
		t.Fatal("默认策略必须禁止高风险动作")
	}
	if pol.BudgetTokens != DefaultBudgetTokens {
		t.Fatalf("默认预算 = %d, want %d", pol.BudgetTokens, DefaultBudgetTokens)
	}
}

// TestUpsertRejectsInvalidPolicy：负值/空 domain 没有护栏语义，挡在库外。
func TestUpsertRejectsInvalidPolicy(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	for _, p := range []*SitePolicy{
		{Domain: ""},
		{Domain: "a.example", RatePerSec: -1},
		{Domain: "a.example", MaxConcurrency: -1},
		{Domain: "a.example", BudgetTokens: -1},
	} {
		if err := store.Upsert(ctx, p); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("Upsert(%+v) 应返回 ErrInvalidPolicy，got %v", p, err)
		}
	}
}

// TestMigrateIdempotentSharedDB 覆盖 design D13：与 runmodel 共用同一数据库
// 文件时各自迁移互不干扰，policy 迁移可重复执行（幂等）。
func TestMigrateIdempotentSharedDB(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	// 先落 runmodel 的表，再在同一连接上做 policy 迁移两次。
	if _, err := runmodel.NewStoreOn(db); err != nil {
		t.Fatalf("runmodel.NewStoreOn: %v", err)
	}
	store, err := NewStoreOn(db)
	if err != nil {
		t.Fatalf("NewStoreOn: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("Migrate 二次执行: %v", err)
	}

	ctx := context.Background()
	if err := store.Upsert(ctx, &SitePolicy{Domain: "d.example", RatePerSec: 1, MaxConcurrency: 1}); err != nil {
		t.Fatalf("共库 Upsert: %v", err)
	}
	// runmodel 自有表未被触碰：其记账表仍可正常工作。
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM runmodel_schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("runmodel 记账表被破坏: %v", err)
	}
	if n == 0 {
		t.Fatal("runmodel 迁移记录丢失")
	}
}
