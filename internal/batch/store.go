// store.go 冻结 BATCH/BATCH_ROW 簿记存储接口（tasks 4.1，spec batch-execution
// 「批次簿记与断点续跑」，design D3）：行终态唯一真理源。调用方（下发流控/
// 断点续跑/汇聚导出/M5 工具面）只经 Store 接口读写，不感知存储引擎细节——
// 接口签名只出现 context 与本包类型，绝不暴露 *sql.DB / 引擎专有能力
// （服务化换 Postgres 不改本接口，蓝图 05 §8；接口无引擎泄漏由编译期保证：
// 实现文件之外零 database/sql import）。
package batch

import (
	"context"
	"errors"
)

// ErrInvalidRecord 表示写入载荷缺必填字段或状态取值非法（调用方编程错误，
// 与 ErrBatchNotFound/ErrRowNotFound 的"目标不存在"语义区分）。
var ErrInvalidRecord = errors.New("batch: invalid record")

// Store 是批次簿记持久化接口。实现必须保证：
//   - 全部字段原样持久化（inputs/outputs 中机密只以 %vault:...% 占位形态
//     经过，身份只以别名出现，I-5）；
//   - 迁移不触 skill-registry / locator / run-model 既有表（design D3）；
//   - 不向调用方暴露任何数据库引擎专有能力。
type Store interface {
	// CreateBatch 写入一条新 BATCH 记录；batch_id 冲突返回错误。
	CreateBatch(ctx context.Context, b *Batch) error

	// GetBatch 按 batch_id 精确查询；不存在返回 ErrBatchNotFound。
	GetBatch(ctx context.Context, batchID string) (*Batch, error)

	// UpdateBatchStatus 更新批次状态（dry-run 放量/停批/暂停/完成的流控
	// 决策落库）；不存在返回 ErrBatchNotFound。
	UpdateBatchStatus(ctx context.Context, batchID string, status BatchStatus) error

	// PutRows 幂等 upsert 行集合（按 (batch_id, row_id) 对齐）：已存在的
	// 行全量覆盖、不存在的行插入——增量重传与重复导入靠此收敛。
	PutRows(ctx context.Context, batchID string, rows []*Row) error

	// UpdateRow 全量更新一行（状态/run_id/version/reason/duration/outputs
	// 回执落库）；不存在返回 ErrRowNotFound。
	UpdateRow(ctx context.Context, batchID string, row *Row) error

	// GetRow 按 (batch_id, row_id) 精确查询；不存在返回 ErrRowNotFound。
	GetRow(ctx context.Context, batchID, rowID string) (*Row, error)

	// ListRows 按 batch_id 查全部行，按 RowID 数值序（导入行序）返回——
	// 下发窗口与汇聚都依赖此确定顺序。
	ListRows(ctx context.Context, batchID string) ([]*Row, error)

	// ListNonTerminalRows 枚举非终态行（pending/running），断点续跑对账
	// 消费；终态行绝不出现在结果中（不重复执行）。
	ListNonTerminalRows(ctx context.Context, batchID string) ([]*Row, error)

	// Close 释放底层存储资源（连接生命周期归调用方时为空操作）。
	Close() error
}

// validBatchStatus 校验批次状态取值（batch.go 冻结枚举，本文件不改契约，
// 只做写入口防御）。
func validBatchStatus(s BatchStatus) bool {
	switch s {
	case BatchCreated, BatchDryRun, BatchRunning, BatchPaused, BatchStopped, BatchCompleted:
		return true
	}
	return false
}
