package policy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 驱动（与 registry/runmodel 一致：避免 CGO 破坏单二进制交叉编译）
)

// sqliteStore 是 Store 的 SQLite 参考实现（tasks 3.1）。
// 本文件之外不出现 SQLite 专有 API（spec：接口抽象、存储可移植）。
type sqliteStore struct {
	db *sql.DB
}

var _ Store = (*sqliteStore)(nil)

// timeLayout 用 RFC3339Nano 文本承载时刻：可移植、可比较（与 runmodel 一致）。
const timeLayout = time.RFC3339Nano

// OpenSQLite 打开（或创建）SQLite 库并执行 policy 自有迁移。
// 与 skill-registry/runmodel 复用同一数据库文件（design D13）；
// 内存库可用 ":memory:"。
func OpenSQLite(dsn string) (Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("policy: open sqlite: %w", err)
	}
	// 单连接串行化：规避内存库"每连接一个库"陷阱，写事务天然互斥（低频写）。
	db.SetMaxOpenConns(1)

	if err := Migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &sqliteStore{db: db}, nil
}

// NewStoreOn 在既有数据库连接上构造 Store（与 registry/runmodel 共库装配用），
// 并确保 policy 自有迁移已应用。连接生命周期归调用方，Close 不关闭它。
func NewStoreOn(db *sql.DB) (Store, error) {
	if err := Migrate(db); err != nil {
		return nil, err
	}
	return &sqliteStore{db: db}, nil
}

func (s *sqliteStore) Close() error { return s.db.Close() }

func (s *sqliteStore) Upsert(ctx context.Context, p *SitePolicy) error {
	if err := p.Validate(); err != nil {
		return err
	}
	zones, err := json.Marshal(zonesOrEmpty(p.ForbiddenZones))
	if err != nil {
		return fmt.Errorf("policy: marshal forbidden_zones: %w", err)
	}
	// 可移植 upsert：先 UPDATE 后 INSERT，避免各引擎方言分叉的 ON CONFLICT。
	// 单连接串行化下两步之间无并发写窗口。
	now := time.Now().UTC().Format(timeLayout)
	res, err := s.db.ExecContext(ctx, `UPDATE site_policy SET
		rate_per_sec = ?, max_concurrency = ?, forbidden_zones = ?,
		allow_high_risk = ?, budget_tokens = ?, updated_at = ?
		WHERE domain = ?`,
		p.RatePerSec, p.MaxConcurrency, string(zones),
		boolToInt(p.AllowHighRisk), p.BudgetTokens, now, p.Domain)
	if err != nil {
		return fmt.Errorf("policy: update site_policy: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("policy: rows affected: %w", err)
	}
	if n > 0 {
		return nil
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO site_policy
		(domain, rate_per_sec, max_concurrency, forbidden_zones,
		 allow_high_risk, budget_tokens, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		p.Domain, p.RatePerSec, p.MaxConcurrency, string(zones),
		boolToInt(p.AllowHighRisk), p.BudgetTokens, now)
	if err != nil {
		return fmt.Errorf("policy: insert site_policy: %w", err)
	}
	return nil
}

func (s *sqliteStore) Get(ctx context.Context, domain string) (*SitePolicy, error) {
	row := s.db.QueryRowContext(ctx, `SELECT domain, rate_per_sec, max_concurrency,
		forbidden_zones, allow_high_risk, budget_tokens
		FROM site_policy WHERE domain = ?`, domain)
	p, err := scanPolicy(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrPolicyNotFound, domain)
	}
	return p, err
}

func (s *sqliteStore) List(ctx context.Context) ([]*SitePolicy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT domain, rate_per_sec, max_concurrency,
		forbidden_zones, allow_high_risk, budget_tokens
		FROM site_policy ORDER BY domain`)
	if err != nil {
		return nil, fmt.Errorf("policy: list site_policy: %w", err)
	}
	defer rows.Close()

	var ps []*SitePolicy
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
	return ps, rows.Err()
}

// scanner 抽象 *sql.Row 与 *sql.Rows 的共同 Scan 面。
type scanner interface{ Scan(dest ...any) error }

func scanPolicy(sc scanner) (*SitePolicy, error) {
	var (
		p        SitePolicy
		zones    string
		highRisk int
	)
	err := sc.Scan(&p.Domain, &p.RatePerSec, &p.MaxConcurrency,
		&zones, &highRisk, &p.BudgetTokens)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(zones), &p.ForbiddenZones); err != nil {
		return nil, fmt.Errorf("policy: unmarshal forbidden_zones: %w", err)
	}
	p.AllowHighRisk = highRisk != 0
	return &p, nil
}

// zonesOrEmpty 保证空集合编码为 "[]" 而非 "null"：读回后 nil/空的差异
// 不应取决于写入方是否初始化过切片。
func zonesOrEmpty(zones []string) []string {
	if zones == nil {
		return []string{}
	}
	return zones
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
