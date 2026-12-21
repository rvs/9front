package main

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nixy/internal/rootfs"
	"nixy/internal/target"
)

func TestReadKernelFromA9PServer(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "amd64"), 0o755)
	os.WriteFile(filepath.Join(dir, "amd64", "9pc64"), []byte("KERNEL"), 0o644)
	os.WriteFile(filepath.Join(dir, "empty"), nil, 0o644)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	fs := rootfs.New(dir)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go fs.Serve(c)
		}
	}()
	url := "9p://127.0.0.1:" + strconv.Itoa(l.Addr().(*net.TCPAddr).Port) + "/amd64/9pc64"
	vm := &target.Target{Name: "vm", NetRoot: true}
	et := &target.Target{Name: "et"}
	for _, tc := range []struct {
		t    *target.Target
		root bool
	}{{vm, true}, {vm, false}, {et, true}} {
		k, addr, err := readKernel(t.Context(), url, tc.t, tc.root)
		// not on port 564, so never a network root
		if err != nil || string(k) != "KERNEL" || addr != nil {
			t.Errorf("%s %v: %q %q %v", tc.t.Name, tc.root, k, addr, err)
		}
	}
	for name, want := range map[string]string{
		strings.Replace(url, "9pc64", "nonesuch", 1):    "not exist",
		strings.Replace(url, "amd64/9pc64", "empty", 1): "is empty",
		"9p://127.0.0.1":                      "names no file",
		"9front://127.0.0.1:1564/amd64/9pc64": "not 9front://",
	} {
		if _, _, err := readKernel(t.Context(), name, vm, true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", name, err, want)
		}
	}
	// a file is a file
	if k, addr, err := readKernel(t.Context(), filepath.Join(dir, "amd64", "9pc64"), vm, true); err != nil || string(k) != "KERNEL" || addr != nil {
		t.Errorf("file: %q %q %v", k, addr, err)
	}
}
