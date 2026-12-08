package store

import (
	"context"
	"errors"
	"testing"
)

func TestSettings(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	if _, err := st.GetSetting(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的 key 应返回 ErrNotFound，得到 %v", err)
	}
	if err := st.SetSetting(ctx, "setup_version", "1"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, "setup_version", "2"); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetSetting(ctx, "setup_version")
	if err != nil {
		t.Fatal(err)
	}
	if got != "2" {
		t.Fatalf("value=%q", got)
	}
}
