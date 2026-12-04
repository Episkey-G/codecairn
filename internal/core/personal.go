package core

import (
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Personal 是个人的模型设置：~/.config/codecairn/models.yml，由 codecairn ui 的模型页读写，也可以手改。
// 不在知识库里：自己用哪个模型、加了哪些端点是个人的事，不该随知识库进 git。密钥不在这里（见 internal/secrets）。
type Personal struct {
	// Providers 是服务商：内置的（deepseek、minimax…）在这里只记改过的地址和启用的模型；自己加的整份都在这里
	Providers map[string]Provider `yaml:"providers,omitempty"`
	// Models 是旧写法：一个名字对应一个完整端点。还认，但模型页不再写
	Models  map[string]ModelConfig `yaml:"models,omitempty"`
	Distill struct {
		Model      string `yaml:"model,omitempty"`
		JudgeModel string `yaml:"judge_model,omitempty"`
	} `yaml:"distill,omitempty"`
	Bench struct {
		Models []string `yaml:"models,omitempty"`
	} `yaml:"bench,omitempty"`
}

// PersonalPath 是个人模型设置文件的位置。
func PersonalPath() string { return filepath.Join(filepath.Dir(UserConfigPath()), "models.yml") }

// LoadPersonal 读个人模型设置；没有或写坏了时返回空设置和错误（错误只用于提示，不挡别的功能）。
func LoadPersonal() (Personal, error) {
	var p Personal
	data, err := os.ReadFile(PersonalPath())
	if err != nil {
		if os.IsNotExist(err) {
			return p, nil
		}
		return p, err
	}
	if err := yaml.Unmarshal(data, &p); err != nil {
		return Personal{}, Errorf("%s 写得不对：%v", Display(PersonalPath()), err)
	}
	return p, nil
}

// SavePersonal 写个人模型设置（整份覆盖，权限 0600）。
func SavePersonal(p Personal) error {
	path := PersonalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := yaml.Marshal(p)
	if err != nil {
		return err
	}
	head := "# codecairn 个人模型设置：codecairn ui 的模型页会改写这个文件。密钥不在这里（钥匙串或 credentials 文件）。\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append([]byte(head), data...), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
