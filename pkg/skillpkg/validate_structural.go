package skillpkg

import (
	"bytes"
	"fmt"
	"strings"
	"sync"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// schema 编译只做一次并缓存：SchemaJSON 是编译期嵌入的常量，
// 编译失败属程序性错误，但仍以 structural issue 报告而非 panic（校验器不得中断调用方）。
var (
	schemaCompileOnce sync.Once
	schemaCompiled    *jsonschema.Schema
	schemaCompileErr  error

	// jsonschema v6 的错误文案需要一个 message.Printer 本地化。
	schemaMsgPrinter = message.NewPrinter(language.English)
)

func loadCompiledSchema() (*jsonschema.Schema, error) {
	schemaCompileOnce.Do(func() {
		schemaDoc, err := jsonschema.UnmarshalJSON(bytes.NewReader(SchemaJSON))
		if err != nil {
			schemaCompileErr = fmt.Errorf("embedded schema is not valid JSON: %w", err)
			return
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource(SchemaURL, schemaDoc); err != nil {
			schemaCompileErr = fmt.Errorf("add schema resource: %w", err)
			return
		}
		schemaCompiled, schemaCompileErr = c.Compile(SchemaURL)
	})
	return schemaCompiled, schemaCompileErr
}

// validateStructural 用嵌入的 JSON Schema 校验文档结构（任务 2.1）。
// 聚合全部叶子错误，不首错即停。
func validateStructural(doc []byte, report *Report) {
	schema, err := loadCompiledSchema()
	if err != nil {
		report.Add("", CategoryStructural, err.Error())
		return
	}

	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(doc))
	if err != nil {
		report.Add("", CategoryStructural, fmt.Sprintf("文档不是合法 JSON: %v", err))
		return
	}

	verr := schema.Validate(inst)
	if verr == nil {
		return
	}
	ve, ok := verr.(*jsonschema.ValidationError)
	if !ok {
		report.Add("", CategoryStructural, verr.Error())
		return
	}
	for _, leaf := range collectLeafCauses(ve) {
		report.Add(
			jsonPointer(leaf.InstanceLocation),
			CategoryStructural,
			leaf.ErrorKind.LocalizedString(schemaMsgPrinter),
		)
	}
}

// collectLeafCauses 深度优先收集全部叶子错误（无嵌套 Causes 的节点）。
func collectLeafCauses(ve *jsonschema.ValidationError) []*jsonschema.ValidationError {
	if len(ve.Causes) == 0 {
		return []*jsonschema.ValidationError{ve}
	}
	var leaves []*jsonschema.ValidationError
	for _, c := range ve.Causes {
		leaves = append(leaves, collectLeafCauses(c)...)
	}
	return leaves
}

// jsonPointer 把 instance location tokens 拼为 RFC 6901 JSON Pointer。
func jsonPointer(tokens []string) string {
	var sb strings.Builder
	for _, tok := range tokens {
		sb.WriteByte('/')
		sb.WriteString(escapePtrToken(tok))
	}
	return sb.String()
}

// escapePtrToken 做 RFC 6901 转义：~ → ~0、/ → ~1。
func escapePtrToken(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	return strings.ReplaceAll(tok, "/", "~1")
}
