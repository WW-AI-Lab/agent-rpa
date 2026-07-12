// export.go 实现汇聚结果的三格式导出（batch-parameter-template tasks 5.2；
// spec batch-execution「导出与失败行重试模板」；design Risks「文件堆积」）：
// CSV/JSON 编码、流式写文件入口、文件名约定与按批次清理接口。XLSX 编码在
// export_xlsx.go——excelize 依赖单文件隔离（design D10），本文件零 OOXML 依赖。
//
// 三格式语义一致的实现方式：全部从同一 Result 派生，列序 = Result.Columns，
// 文本格式（CSV/XLSX 单元格字符串形态）统一经 cellString 序列化，JSON 保留
// 原生类型——语义单点，新增格式不动汇聚层。
package batch

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// 导出文件名约定：文件名可由 batchID 确定性反推，簿记引用（切片 C）与
// CleanupBatchFiles 据此对齐，无需目录扫描。
const (
	resultFilePattern = "batch_%s_result.%s"
	retryFilePattern  = "batch_%s_retry.csv"
)

// ExportFileName 返回批次结果导出文件名（batch_<id>_result.<ext>）。
func ExportFileName(batchID string, format FileFormat) string {
	return fmt.Sprintf(resultFilePattern, batchID, string(format))
}

// RetryFileName 返回批次失败行重试模板文件名（batch_<id>_retry.csv）。
func RetryFileName(batchID string) string {
	return fmt.Sprintf(retryFilePattern, batchID)
}

// ExportRef 是导出文件引用：簿记记录与 M5 工具面 `export_ref` 返回形状的
// 载体（蓝图 06 预留 `batch_id, summary, export_ref`）。
type ExportRef struct {
	BatchID string
	Format  FileFormat
	Path    string
}

// ExportCSV 把汇聚结果编码为 CSV：首行表头（保留列+输入列+输出列同序），
// 空值空串、_duration 毫秒整数、_heal true/false。
func ExportCSV(res *Result) []byte {
	var buf bytes.Buffer
	if err := writeResultCSV(res, &buf); err != nil {
		// bytes.Buffer 不产生写错误；至此失败意味着编码器契约被破坏。
		panic(fmt.Sprintf("batch: CSV 导出编码失败: %v", err))
	}
	return buf.Bytes()
}

// ExportJSON 把汇聚结果编码为 JSON 数组 of object：键集合 = Columns，
// 空值 null，_duration 毫秒整数、_heal 原生 bool。
func ExportJSON(res *Result) []byte {
	var buf bytes.Buffer
	if err := writeResultJSON(res, &buf); err != nil {
		// 单元格值域是导入规范化/output 解码产物（JSON 可编码类型闭包），
		// 至此失败意味着上游放进了不可序列化值。
		panic(fmt.Sprintf("batch: JSON 导出编码失败: %v", err))
	}
	return buf.Bytes()
}

// WriteExport 把汇聚结果流式写入 path 指定文件（design Risks：万行级导出
// 不整体驻留内存——CSV/JSON 逐行经 bufio 落盘，XLSX 经 excelize 流出）。
func WriteExport(res *Result, format FileFormat, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("batch: 创建导出文件 %s: %w", path, err)
	}
	w := bufio.NewWriter(f)
	switch format {
	case FormatCSV:
		err = writeResultCSV(res, w)
	case FormatJSON:
		err = writeResultJSON(res, w)
	case FormatXLSX:
		err = writeResultXLSX(res, w)
	default:
		err = fmt.Errorf("未知导出格式 %q", format)
	}
	if err == nil {
		err = w.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("batch: 导出 %s 到 %s: %w", format, path, err)
	}
	return nil
}

// CleanupBatchFiles 按批次删除 dir 下全部导出文件（三格式结果 + 重试模板）。
// 文件不存在视为已清理（幂等）；其余删除失败聚合返回，调用方降级告警
// （design Risks「文件堆积」：簿记引用 + 按批次清理，配额治理归 Open Questions）。
func CleanupBatchFiles(dir, batchID string) error {
	names := []string{
		ExportFileName(batchID, FormatCSV),
		ExportFileName(batchID, FormatXLSX),
		ExportFileName(batchID, FormatJSON),
		RetryFileName(batchID),
	}
	var errs []error
	for _, name := range names {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func writeResultCSV(res *Result, w io.Writer) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(res.Columns); err != nil {
		return err
	}
	record := make([]string, len(res.Columns))
	for _, row := range res.Rows {
		for i, name := range res.Columns {
			record[i] = cellText(row[name])
		}
		if err := cw.Write(record); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// writeResultJSON 逐行编码（数组元素级流式）：行对象整体 Marshal，键按
// 字典序稳定输出（map 序列化语义），不整批驻留编码缓冲。
func writeResultJSON(res *Result, w io.Writer) error {
	if _, err := io.WriteString(w, "[\n"); err != nil {
		return err
	}
	for i, row := range res.Rows {
		if i > 0 {
			if _, err := io.WriteString(w, ",\n"); err != nil {
				return err
			}
		}
		b, err := json.Marshal(row)
		if err != nil {
			return err
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, "\n]\n")
	return err
}

// cellText 是单元格值 → 文本格式（CSV/XLSX/重试模板）字符串形态的单点：
// int64 十进制、float64 最短表示、bool true/false、array/object JSON、
// nil 空串——与导入侧按声明类型解析回的语义往返一致。
func cellText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case []any, map[string]any:
		b, err := json.Marshal(x)
		if err != nil {
			panic(fmt.Sprintf("batch: 单元格 JSON 序列化失败: %v", err))
		}
		return string(b)
	default:
		return fmt.Sprintf("%v", x)
	}
}
