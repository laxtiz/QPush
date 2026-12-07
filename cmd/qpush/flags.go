package main

import (
	"flag"
	"os"
)

// newFlagSet 创建统一风格（错误输出到 stderr）的 flag 集合。
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}
