package vault

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 驱动（与 registry/runmodel 一致：避免 CGO 破坏单二进制交叉编译）
)

// sqliteStore 是 Store 的 SQLite 参考实现（tasks 4.1）。
// 本文件之外不出现 SQLite 专有 API（存储可移植，蓝图 05 §8）。
type sqliteStore struct {
	db *sql.DB
}

var _ Store = (*sqliteStore)(nil)

// timeLayout 与 runmodel 一致：RFC3339Nano 文本，字典序 == 时序。
const timeLayout = time.RFC3339Nano

// OpenSQLite 打开（或创建）SQLite 库并执行 vault 自有迁移。
// 可与 skill-registry/runmodel 复用同一数据库文件（design D13）。
func OpenSQLite(dsn string) (Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("vault: open sqlite: %w", err)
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
// 并确保 vault 自有迁移已应用。连接生命周期归调用方。
func NewStoreOn(db *sql.DB) (Store, error) {
	if err := Migrate(db); err != nil {
		return nil, err
	}
	return &sqliteStore{db: db}, nil
}

func (s *sqliteStore) Put(ctx context.Context, rec Record) error {
	if rec.Key == "" {
		return fmt.Errorf("%w：key 为空", ErrBadRef)
	}
	if !rec.Kind.Valid() {
		return fmt.Errorf("vault: 非法机密类别 %q", rec.Kind)
	}
	now := rec.UpdatedAt
	if now.IsZero() {
		now = time.Now()
	}
	created := rec.CreatedAt
	if created.IsZero() {
		created = now
	}
	// upsert 保留首次 created_at：覆盖写是密钥轮换/凭据更新的常规路径。
	_, err := s.db.ExecContext(ctx, `INSERT INTO vault_secret
		(key, kind, ciphertext, created_at, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			kind = excluded.kind,
			ciphertext = excluded.ciphertext,
			updated_at = excluded.updated_at`,
		rec.Key, string(rec.Kind), base64.StdEncoding.EncodeToString(rec.Ciphertext),
		created.UTC().Format(timeLayout), now.UTC().Format(timeLayout))
	if err != nil {
		return fmt.Errorf("vault: put %s: %w", rec.Key, err)
	}
	return nil
}

func (s *sqliteStore) Get(ctx context.Context, key string) (*Record, error) {
	row := s.db.QueryRowContext(ctx, `SELECT key, kind, ciphertext, created_at, updated_at
		FROM vault_secret WHERE key = ?`, key)

	var (
		rec                       Record
		kind, ct, createdAt, upAt string
	)
	err := row.Scan(&rec.Key, &kind, &ct, &createdAt, &upAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, key)
	}
	if err != nil {
		return nil, fmt.Errorf("vault: get %s: %w", key, err)
	}
	rec.Kind = SecretKind(kind)
	if rec.Ciphertext, err = base64.StdEncoding.DecodeString(ct); err != nil {
		return nil, fmt.Errorf("vault: decode ciphertext of %s: %w", key, err)
	}
	if rec.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, err
	}
	if rec.UpdatedAt, err = parseTime(upAt); err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *sqliteStore) Delete(ctx context.Context, key string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM vault_secret WHERE key = ?`, key)
	if err != nil {
		return fmt.Errorf("vault: delete %s: %w", key, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("vault: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, key)
	}
	return nil
}

func (s *sqliteStore) List(ctx context.Context, kind SecretKind) ([]Entry, error) {
	query := `SELECT key, kind, created_at, updated_at FROM vault_secret`
	var args []any
	if kind != "" {
		query += ` WHERE kind = ?`
		args = append(args, string(kind))
	}
	query += ` ORDER BY key`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("vault: list: %w", err)
	}
	defer rows.Close()

	var entries []Entry
	for rows.Next() {
		var (
			e                  Entry
			k, createdAt, upAt string
		)
		if err := rows.Scan(&e.Key, &k, &createdAt, &upAt); err != nil {
			return nil, fmt.Errorf("vault: scan entry: %w", err)
		}
		e.Kind = SecretKind(k)
		if e.CreatedAt, err = parseTime(createdAt); err != nil {
			return nil, err
		}
		if e.UpdatedAt, err = parseTime(upAt); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func parseTime(raw string) (time.Time, error) {
	t, err := time.Parse(timeLayout, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("vault: parse time %q: %w", raw, err)
	}
	return t, nil
}
