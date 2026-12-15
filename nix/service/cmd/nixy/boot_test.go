package main

import (
	"strings"
	"testing"

	"nixy/internal/target"
)

func TestPrintListAligns(t *testing.T) {
	var b strings.Builder
	printList(&b, []target.Info{
		{Name: "bvf", Style: "uboot", Doc: "a board"},
		{Name: "qemu-riscv64", Style: "qemu", Doc: "QEMU of riscv64"},
	})
	want := "bvf           uboot  a board\n" +
		"qemu-riscv64  qemu   QEMU of riscv64\n"
	if got := b.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
