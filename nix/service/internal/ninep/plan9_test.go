// bvf-lab: tests of plain 9P2000 (plan9.go); original to bvf-lab.

package ninep

import (
	"encoding/binary"
	"io"
	"net"
	"reflect"
	"testing"
	"time"

	"bvflab/internal/ninep/linux"
)

func TestPlan9EncodeDecode(t *testing.T) {
	d := Dir{Type: 1, Dev: 2, QID: QID{Type: TypeDir, Version: 3, Path: 4}, Mode: plan9DMDIR | 0755,
		Atime: 5, Mtime: 6, Length: 7, Name: "rc", UID: "glenda", GID: "sys", MUID: "bootes"}
	for _, m := range []message{
		&t9auth{afid: 1, UserName: "glenda", AName: "/"},
		&t9attach{fid: 1, afid: noFID, UserName: "glenda", AName: ""},
		&rerror{Ename: "file does not exist"},
		&topen{fid: 3, Mode: plan9ORDWR | plan9OTRUNC},
		&ropen{QID: QID{Path: 9}, IoUnit: 8168},
		&tcreate{fid: 3, Name: "x", Perm: plan9DMDIR | 0775, Mode: plan9OREAD},
		&rcreate{ropen{QID: QID{Path: 10}, IoUnit: 8168}},
		&tstat{fid: 4},
		&rstat{Dir: d},
		&twstat{fid: 4, Dir: d},
		&rwstat{},
	} {
		var b buffer
		m.encode(&b)
		if m.typ() != msgRwstat && len(b.data) == 0 {
			t.Errorf("%v encodes to nothing", m)
		}
		m2, err := msg9P2000Registry.get(0, m.typ())
		if err != nil {
			t.Fatalf("%v: %v", m, err)
		}
		b2 := buffer{data: b.data}
		m2.decode(&b2)
		if b2.isOverrun() || len(b2.data) != 0 {
			t.Errorf("%v: overrun %v, %d bytes left", m, b2.isOverrun(), len(b2.data))
		}
		if !reflect.DeepEqual(m, m2) {
			t.Errorf("%v decodes as %v", m, m2)
		}
		if m.String() == "" {
			t.Errorf("%T has no String", m)
		}
	}
}

// A stat record whose size disagrees with its contents is refused.
func TestPlan9DirSizeMustMatch(t *testing.T) {
	d := Dir{Name: "f"}
	var b buffer
	d.encode(&b)
	binary.LittleEndian.PutUint16(b.data, uint16(d.size()+1))
	b.data = append(b.data, 0)
	var d2 Dir
	b2 := buffer{data: b.data}
	d2.decode(&b2)
	if !b2.isOverrun() {
		t.Error("decoded a record with the wrong size")
	}
}

// Both dialects share the message types they have in common, and
// differ in the rest.
func TestPlan9Registry(t *testing.T) {
	for _, typ := range []msgType{msgTopen, msgTcreate, msgTstat, msgTwstat} {
		if _, err := msgDotLRegistry.get(0, typ); err == nil {
			t.Errorf("9P2000.L has message type %d", typ)
		}
	}
	for _, typ := range []msgType{msgTlopen, msgTlcreate, msgTgetattr, msgTreaddir} {
		if _, err := msg9P2000Registry.get(0, typ); err == nil {
			t.Errorf("9P2000 has message type %d", typ)
		}
	}
}

func TestPlan9Errors(t *testing.T) {
	if e := plan9Error(newErr(linux.ENOENT)); e.Ename != "file does not exist" {
		t.Errorf("ENOENT is %q", e.Ename)
	}
	if e := plan9Error(&rlerror{Error: 125}); e.Ename == "" { // ECANCELED, unmapped
		t.Error("unmapped errno has no message")
	}
}

func TestLookupUsers(t *testing.T) {
	users := lookupUsers()
	if u, g := users(0, 0); u != "root" || g != "root" {
		t.Errorf("0:0 is %s:%s", u, g)
	}
	if u, g := users(4000000, 4000000); u != "4000000" || g != "4000000" {
		t.Errorf("unknown ids are %s:%s", u, g)
	}
}

// The reply to a message that does not decode is an Rerror in 9P2000,
// not an Rlerror.
func TestPlan9DecodeErrorIsRerror(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	go NewServer(nil).Handle(a, a)
	b.SetDeadline(time.Now().Add(5 * time.Second))

	rpc := func(typ msgType, body []byte) (msgType, []byte) {
		t.Helper()
		m := binary.LittleEndian.AppendUint32(nil, uint32(7+len(body)))
		m = append(m, byte(typ), 1, 0)
		if _, err := b.Write(append(m, body...)); err != nil {
			t.Fatal(err)
		}
		hdr := make([]byte, 7)
		if _, err := io.ReadFull(b, hdr); err != nil {
			t.Fatal(err)
		}
		r := make([]byte, binary.LittleEndian.Uint32(hdr)-7)
		if _, err := io.ReadFull(b, r); err != nil {
			t.Fatal(err)
		}
		return msgType(hdr[4]), r
	}
	v := binary.LittleEndian.AppendUint32(nil, 8192)
	v = append(binary.LittleEndian.AppendUint16(v, 6), "9P2000"...)
	if typ, _ := rpc(msgTversion, v); typ != msgRversion {
		t.Fatalf("Tversion: reply %d", typ)
	}
	// Tstat with two of the fid's four bytes.
	typ, r := rpc(msgTstat, []byte{1, 2})
	if typ != msgRerror || len(r) < 3 {
		t.Errorf("short Tstat: reply %d %q", typ, r)
	}
}
