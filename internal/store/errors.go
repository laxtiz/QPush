package store

import "errors"

// ErrNotFound 表示记录不存在。
var ErrNotFound = errors.New("记录不存在")

// ErrAmbiguous 表示前缀匹配到多条记录。
var ErrAmbiguous = errors.New("匹配到多条记录")
