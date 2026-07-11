package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// EnvConfigPath 是配置路径环境变量名（spec「配置文件定位与解析」）。
const EnvConfigPath = "PRAXIS_CONFIG"

// FileName 沿用蓝图/路线图的 praxis.config 措辞（design.md D4），不用 .yaml 后缀。
const FileName = "praxis.config"

// Origin 标识配置来自哪一级候选，供 daemon 记录来源日志。
type Origin string

const (
	OriginFlag    Origin = "flag"    // --config 显式路径
	OriginEnv     Origin = "env"     // PRAXIS_CONFIG 环境变量
	OriginCWD     Origin = "cwd"     // ./praxis.config
	OriginHome    Origin = "home"    // ~/.praxis/praxis.config
	OriginDefault Origin = "default" // 无任何配置文件，内置默认
)

// Source 描述本次加载实际使用的配置来源。
type Source struct {
	Origin Origin
	Path   string // Origin 为 default 时为空
}

// IsDefault 报告是否回退到了内置默认配置。spec 要求 daemon 在此情况输出
// 一条 warn 日志，由调用方据此判断。
func (s Source) IsDefault() bool { return s.Origin == OriginDefault }

// Load 按优先级定位并加载配置：explicitPath（--config）> PRAXIS_CONFIG >
// ./praxis.config > ~/.praxis/praxis.config；全部缺失时返回内置默认配置。
// 返回前完成校验，失败时错误已逐项聚合，调用方直接失败退出即可。
func Load(explicitPath string) (*Config, Source, error) {
	src, err := locate(explicitPath)
	if err != nil {
		return nil, Source{}, err
	}

	cfg := Default()
	if !src.IsDefault() {
		if cfg, err = parseFile(src.Path); err != nil {
			return nil, src, err
		}
	}
	if err := cfg.Validate(); err != nil {
		return nil, src, err
	}
	return cfg, src, nil
}

// locate 只做候选路径决策。显式路径与环境变量表达了用户的明确意图，
// 文件缺失按错误处理而非静默降级；cwd/home 候选缺失则继续向下。
func locate(explicitPath string) (Source, error) {
	if explicitPath != "" {
		if err := statFile(explicitPath); err != nil {
			return Source{}, fmt.Errorf("--config 指定的配置文件 %s 不可用: %w", explicitPath, err)
		}
		return Source{Origin: OriginFlag, Path: explicitPath}, nil
	}
	if envPath := os.Getenv(EnvConfigPath); envPath != "" {
		if err := statFile(envPath); err != nil {
			return Source{}, fmt.Errorf("%s 指定的配置文件 %s 不可用: %w", EnvConfigPath, envPath, err)
		}
		return Source{Origin: OriginEnv, Path: envPath}, nil
	}

	cwdPath := FileName
	switch err := statFile(cwdPath); {
	case err == nil:
		return Source{Origin: OriginCWD, Path: cwdPath}, nil
	case !errors.Is(err, fs.ErrNotExist):
		return Source{}, fmt.Errorf("检查配置文件 %s 失败: %w", cwdPath, err)
	}

	if home, err := os.UserHomeDir(); err == nil {
		homePath := filepath.Join(home, ".praxis", FileName)
		switch err := statFile(homePath); {
		case err == nil:
			return Source{Origin: OriginHome, Path: homePath}, nil
		case !errors.Is(err, fs.ErrNotExist):
			return Source{}, fmt.Errorf("检查配置文件 %s 失败: %w", homePath, err)
		}
	}

	return Source{Origin: OriginDefault}, nil
}

func statFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s 是目录而非文件", path)
	}
	return nil
}

// parseFile 把 YAML 解码到默认配置之上：文件里出现的字段覆盖默认值，
// 未出现的字段保留默认值，无需手写逐字段回填。
func parseFile(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件 %s 失败: %w", path, err)
	}

	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	// 未知 key、类型不匹配一律报错，防止拼写错误被静默吞掉
	//（spec：SHALL NOT 以部分解析结果继续运行）。
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil {
		// 空文件 / 纯注释文件解码得到 io.EOF，等价全默认，是合法配置。
		if errors.Is(err, io.EOF) {
			return Default(), nil
		}
		return nil, fmt.Errorf("解析配置文件 %s 失败: %w", path, err)
	}
	return cfg, nil
}
