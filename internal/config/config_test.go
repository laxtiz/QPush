package config

import "testing"

func TestAutoSetupDefault(t *testing.T) {
	t.Setenv("APP_ID", "app")
	t.Setenv("APP_SECRET", "secret")
	t.Setenv("AUTO_SETUP", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.AutoSetup {
		t.Fatal("AUTO_SETUP 默认应为 true")
	}

	t.Setenv("AUTO_SETUP", "false")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AutoSetup {
		t.Fatal("AUTO_SETUP=false 应关闭自动初始化")
	}
}
