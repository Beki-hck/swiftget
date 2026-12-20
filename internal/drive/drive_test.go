package drive

import "testing"

func TestPreferD(t *testing.T) {
	old := look
	defer func() { look = old }()
	t.Setenv("SystemDrive", "C:")
	for _, c := range []struct {
		name  string
		fixed bool
		c, d  uint64
		want  bool
	}{
		{"big D:", true, 10, 500, true},
		{"small D: (a recovery part of the disk)", true, 200, 5, false},
		{"DVD drive, USB stick or no D:", false, 10, 500, false},
	} {
		look = func(root string) (bool, uint64) {
			if root == `D:\` {
				return c.fixed, c.d
			}
			return true, c.c
		}
		if PreferD() != c.want {
			t.Errorf("%s: want %v", c.name, c.want)
		}
	}
}
