// Package config 定义、读取和生成项目配置。
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

const FileName = "dexo.yaml"

type Config struct {
	Git GitConfig `yaml:"git"`
}

type GitConfig struct {
	Workflow string         `yaml:"workflow"`
	Remote   string         `yaml:"remote"`
	Branches BranchesConfig `yaml:"branches"`
}

// BranchesConfig 定义团队共享的主干和开发分支名称。
type BranchesConfig struct {
	Main string `yaml:"main"`
	Dev  string `yaml:"dev"`
}

func Default() Config {
	return Config{Git: GitConfig{
		Workflow: "local-feature",
		Remote:   "origin",
		Branches: BranchesConfig{Main: "main", Dev: "dev"},
	}}
}

// Load 读取指定项目根目录下的 dexo.yaml；文件不存在时返回默认配置。
// 省略的字段保留默认值，格式错误、未知字段和无效配置返回错误。
func Load(projectDir string) (*Config, error) {
	cfg := Default()
	path := filepath.Join(projectDir, FileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &cfg, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取配置文件 %q 失败: %w", path, err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); errors.Is(err, io.EOF) {
		return &cfg, nil
	} else if err != nil {
		return nil, fmt.Errorf("解析配置文件 %q 失败: %w", path, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err == nil {
		return nil, fmt.Errorf("配置文件 %q 只能包含一个 YAML 文档", path)
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("解析配置文件 %q 失败: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("配置文件 %q 无效: %w", path, err)
	}
	return &cfg, nil
}

// Create 校验并生成项目配置；只创建新文件，不覆盖已有文件。
func Create(projectDir string, cfg Config) (err error) {
	if err := cfg.validate(); err != nil {
		return fmt.Errorf("项目配置无效: %w", err)
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("编码项目配置失败: %w", err)
	}
	path := filepath.Join(projectDir, FileName)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return fmt.Errorf("创建配置文件 %q 失败: %w", path, err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("关闭配置文件 %q 失败: %w", path, closeErr))
		}
	}()
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("写入配置文件 %q 失败: %w", path, err)
	}
	return nil
}

func (c Config) validate() error {
	fields := []struct{ name, value string }{
		{"git.workflow", c.Git.Workflow},
		{"git.remote", c.Git.Remote},
		{"git.branches.main", c.Git.Branches.Main},
		{"git.branches.dev", c.Git.Branches.Dev},
	}
	for _, field := range fields {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("%s 不能为空", field.name)
		}
	}
	if c.Git.Branches.Main == c.Git.Branches.Dev {
		return errors.New("git.branches.main 和 git.branches.dev 不能相同")
	}
	return nil
}
