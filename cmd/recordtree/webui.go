//go:build webui

package main

import "github.com/yexca/recordtree/web"

func init() { webUI = web.Build() }
