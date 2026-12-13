package qtest

import (
	"testing"

	"bvflab/internal/qemu"
)

// 9rva20 on two harts without Sstc, Svpbmt, Zicbom or Zicboz: both come
// up and the timer, set through SBI, ticks.
func TestRVA20Smoke(t *testing.T) {
	c := boot(t, rva20, qemu.Machine{SMP: 2, CPU: "rv64,sstc=false,svpbmt=false,zicbom=false,zicboz=false"})
	c.Want("l2init: no Zicbom; fences only, not DMA-safe")
	c.RC()
	harts(c, 2)
	c.Has(`sleep 2; echo slept`, "slept")
}
