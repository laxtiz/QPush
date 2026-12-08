// Package buildinfo 保存由 -ldflags 注入的构建信息。
package buildinfo

import (
	"fmt"
	"runtime"
)

// 这些变量在发布构建时通过 -ldflags -X 覆盖。
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// Info 是构建信息快照。
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	Date      string `json:"date"`
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
}

// Current 返回当前二进制构建信息。
func Current() Info {
	return Info{
		Version:   Version,
		Commit:    Commit,
		Date:      Date,
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}

// String 返回一行可读摘要。
func (i Info) String() string {
	return fmt.Sprintf("qpush %s (%s, %s, %s, %s/%s)",
		i.Version, i.Commit, i.Date, i.GoVersion, i.OS, i.Arch)
}
