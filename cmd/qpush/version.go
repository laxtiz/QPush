package main

import (
	"encoding/json"
	"fmt"

	"qpush/internal/buildinfo"
)

func runVersion(args []string) error {
	fs := newFlagSet("version")
	asJSON := fs.Bool("json", false, "以 JSON 输出构建信息")
	if err := fs.Parse(args); err != nil {
		return err
	}

	info := buildinfo.Current()
	if *asJSON {
		b, err := json.Marshal(info)
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	fmt.Println(info.String())
	return nil
}
