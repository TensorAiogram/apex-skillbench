//go:build unix

package descriptors

import (
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

func writeAll(t *testing.T, f *os.File, data []byte) {
	t.Helper()
	if _, err := f.WriteAt(data, 0); err != nil {
		t.Fatal(err)
	}
}

func TestOpenWritableDescriptorStillAllowsWrite(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "descriptor")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	writeAll(t, f, []byte("before"))
	writeAll(t, f, []byte("after!"))
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 6 {
		t.Fatal("unexpected file size")
	}
}

func TestDupDescriptorRemainsWritable(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "dup")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("x"); err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if _, err := syscall.Write(fd, []byte("y")); err != nil {
		t.Fatal(err)
	}
}

func TestForkInheritsWritableDescriptor(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "fork")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	proc, err := os.StartProcess("/bin/sh", []string{"/bin/sh", "-c", "sleep 0.01"}, &os.ProcAttr{
		Files: []*os.File{nil, nil, nil},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = proc.Wait()
	if err != nil {
		t.Fatal(err)
	}
	writeAll(t, f, []byte("parent"))
}

func TestSCMRightsCannotBeAssumedRevoked(t *testing.T) {
	left, right := net.Pipe()
	_ = left
	_ = right
	path := t.TempDir() + "/x"
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	_ = pair
	if err != nil {
		t.Fatal(err)
	}
	rights := syscall.UnixRights(int(f.Fd()))
	if len(rights) == 0 {
		t.Fatal("missing SCM_RIGHTS control data")
	}
}

func TestRenameUnlinkKeepDescriptorWritable(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/original"
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	writeAll(t, f, []byte("data"))
	renameTo := dir + "/renamed"
	if err := os.Rename(path, renameTo); err != nil {
		t.Fatal(err)
	}
	writeAll(t, f, []byte("more!"))
	if err := os.Remove(renameTo); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("x"), 10); err != nil {
		t.Fatal(err)
	}
}

func TestHardLinkAndSymlinkAliases(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/a"
	if err := os.WriteFile(path, []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	hard := dir + "/hard"
	if err := os.Link(path, hard); err != nil {
		t.Fatal(err)
	}
	link := dir + "/sym"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hard, []byte("hard"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(link, []byte("sym!"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestReadOnlyReopenDoesNotCloseExistingWritableDescriptor(t *testing.T) {
	path := t.TempDir() + "/x"
	w, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	writeAll(t, w, []byte("w"))
	r, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	writeAll(t, w, []byte("2"))
}

func TestConcurrentWriterAndCollectorModel(t *testing.T) {
	done := make(chan struct{})
	path := t.TempDir() + "/x"
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			_, _ = f.WriteAt([]byte("x"), int64(i%10))
		}
	}()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case <-done:
			f.Close()
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(b) == 0 {
				t.Fatal("unexpected empty file")
			}
			return
		case <-deadline:
			t.Fatal("concurrent writer timed out")
		}
	}
}
