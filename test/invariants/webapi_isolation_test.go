package invariants

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	webAPIPrefix = "github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	ginImport    = "github.com/gin-gonic/gin"
)

// TestWebAPIImportBoundary 同时守 I-1/I-4/I-5/I-6：Web transport 可以消费
// 窄领域 port，但不得反向进入 daemon/domain，也不得接触 SQL、驱动、Vault
// 解引用、Cognition 或 Agent/MCP 适配层。
func TestWebAPIImportBoundary(t *testing.T) {
	root := moduleRoot(t)
	forEachGoFile(t, root, func(path string, file *ast.File) {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		rel = filepath.ToSlash(rel)
		inWebAPI := strings.HasPrefix(rel, "internal/webapi/")
		productionWebAPI := inWebAPI && !strings.HasSuffix(rel, "_test.go")
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("解析 import %s: %v", rel, err)
			}
			if importPath == ginImport && !inWebAPI {
				t.Errorf("%s: Gin 只能由 internal/webapi import", rel)
			}
			if productionWebAPI && forbiddenWebAPIImport(importPath) {
				t.Errorf("%s: webapi 禁止 import %q", rel, importPath)
			}
			if importPath == webAPIPrefix || strings.HasPrefix(importPath, webAPIPrefix+"/") {
				if forbiddenWebAPIConsumer(rel) {
					t.Errorf("%s: domain/daemon 不得反向 import webapi", rel)
				}
			}
		}
	})
}

func forbiddenWebAPIImport(importPath string) bool {
	for _, forbidden := range []string{
		"database/sql", "modernc.org/sqlite",
		"github.com/WW-AI-Lab/Agent-RPA/internal/cognition",
		"github.com/WW-AI-Lab/Agent-RPA/internal/transport",
		"github.com/WW-AI-Lab/Agent-RPA/internal/agenttools",
		"github.com/WW-AI-Lab/Agent-RPA/internal/mcpserver",
		"github.com/WW-AI-Lab/Agent-RPA/internal/vault",
	} {
		if importPath == forbidden || strings.HasPrefix(importPath, forbidden+"/") {
			return true
		}
	}
	return false
}

func forbiddenWebAPIConsumer(rel string) bool {
	for _, prefix := range []string{
		"internal/daemon/", "internal/orchestrator/", "internal/runmodel/",
		"internal/registry/", "internal/policy/", "internal/observability/",
		"internal/batch/", "internal/cognition/", "internal/transport/",
	} {
		if strings.HasPrefix(rel, prefix) {
			return true
		}
	}
	return false
}

// TestWebAPINeverOwnsListenerOrGenericFileServer 保证 Gin 只提供 Handler；
// listener/Shutdown 仍由 daemon 唯一拥有，下载也只能走显式 artifact resolver。
func TestWebAPINeverOwnsListenerOrGenericFileServer(t *testing.T) {
	root := filepath.Join(moduleRoot(t), "internal", "webapi")
	forEachGoFile(t, root, func(path string, _ *ast.File) {
		if strings.HasSuffix(path, "_test.go") {
			return
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{
			"gin.Default(", ".Run(", "ListenAndServe", "http.FileServer", "http.ServeFile",
			"ResolveSecret(", ".Resolve(",
		} {
			if strings.Contains(string(content), forbidden) {
				t.Errorf("%s 包含禁止调用 %q", path, forbidden)
			}
		}
	})
}

func forEachGoFile(t *testing.T, root string, visit func(string, *ast.File)) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			name := entry.Name()
			if name == ".git" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		visit(path, file)
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 Go 文件失败: %v", err)
	}
}
