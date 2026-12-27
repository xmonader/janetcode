package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Formatting an image file is ordinary work; formatting anything that
// could be a device is not.
func TestClassifyFormatting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symlinks into /dev")
	}
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(root, "old.img"), nil, 0o644))
	must(os.Symlink("/dev/sda", filepath.Join(root, "disk.img")))
	must(os.Symlink("/dev", filepath.Join(root, "d")))
	must(os.Symlink("/dev/no/such", filepath.Join(root, "dangling")))
	must(os.Mkdir(filepath.Join(root, "sub"), 0o755))

	for _, cmd := range []string{
		"mkfs.vfat --help",
		"mkfs.vfat --help 2>&1 | head -5",
		"mke2fs -V 2>&1 | head -2",
		"mkfs --version",
		"mkfs.xfs -V",
		"mkfs.vfat -F 16 p1.img",
		"mkfs.vfat -F 16 -s 1 p1.img 2>&1 | tail -2",
		"mkfs.vfat -F32 -n BOOT old.img",
		"mkfs.vfat -C new.img 1440",
		"mkdosfs -F 12 p1.img",
		"truncate -s 8M e2.img && mke2fs -q -t ext2 -b 1024 -O ^resize_inode,^dir_index e2.img 2>&1 | tail -3",
		"mkfs.ext4 -F -L data -E lazy_itable_init=0 sub/e.img 8M",
		"mkfs -t ext4 p1.img",
		"mkfs.ext4 p1.img > /dev/null",
		"sudo mkfs.ext4 p1.img",
		"sudo mkfs.ext4 -D p1.img",
		"sudo -u root mkfs.vfat -R 32 p1.img",
		"env LC_ALL=C mke2fs p1.img",
		"sh -c 'mkfs.vfat p1.img'",
		"cd sub && mkfs.ext4 e.img",
		"/sbin/mkfs.ext4 -q p1.img",
		"mkfs.xfs p1.img",
		"which mkfs.ext4; ln -s a b",
	} {
		if r, why := Classify(cmd, root); r != RiskOrdinary {
			t.Errorf("Classify(%q) = %v (%s), want ordinary", cmd, r, why)
		}
	}

	for _, cmd := range []string{
		"mkfs.ext4 /dev/sda",
		"mke2fs /dev/sda",
		"/sbin/mke2fs -q /dev/sda",
		"mkdosfs /dev/sdb1",
		"mkfs -t ext4 /dev/sda",
		"mkfs --type=ext4 /dev/sda",
		"mkfs /dev/sda",
		"mkfs.vfat -F 16 /dev/sda",
		"mkfs.ext4 /dev/../dev/sda",
		"mkfs.ext4 sub/../../x.img",
		"mkfs.ext4 //dev//sda",
		"mkfs.ext4 /de''v/sda",
		`mkfs.ext4 /d\ev/sda`,
		"mkfs.ext4 $'/dev/sda'",
		"mkfs.ext4 $DISK",
		`mkfs.ext4 "$DISK"`,
		"mkfs.ext4 ${DISK:-p1.img}",
		"mkfs.ext4 $(echo /dev/sda)",
		"mkfs.ext4 `cat disk`",
		"mkfs.ext4 /dev/sd?",
		"mkfs.ext4 *.img",
		"mkfs.ext4 {p1.img,/dev/sda}",
		"mkfs.ext4 ~/x.img",
		"mkfs.ext4 p1.img /dev/sda",
		"mkfs.ext4 -L x /dev/sda",
		"mkfs.ext4 -L '>' /dev/sda -q p1.img",
		`mkfs.ext4 -L $'\x3e' /dev/md0 -q p1.img`,
		`mkfs.ext4 -L \> /dev/md0 -q p1.img`,
		"mkfs.ext4 -J device=/dev/sda1 p1.img",
		"mkfs.ext4 -z /etc/undo p1.img",
		"mkfs.ext4 $OPTS p1.img",
		"mkfs.ext4 --unheard-of p1.img",
		"mkfs.xfs -l logdev=/dev/sda p1.img",
		"mkfs.btrfs p1.img /dev/sda",
		"mkfs.ext4",
		"mkfs -V -t ext4 /dev/sda",
		"mkfs.ext4 --help /dev/sda",
		"sudo mkfs.ext4 /dev/sda",
		"doas mkfs.ext4 /dev/sda",
		"env X=1 mkfs.ext4 /dev/sda",
		"sh -c 'mkfs.ext4 /dev/sda'",
		`sudo bash -c "mke2fs /dev/sda"`,
		"eval mkfs.ext4 /dev/sda",
		"cd /dev && mkfs.ext4 sda",
		"cd $X && mkfs.ext4 p1.img",
		"env -C /dev mkfs.ext4 sda",
		"sudo -D /dev mkfs.ext4 sda",
		"sudo --chdir=/dev mkfs.ext4 sda",
		"sudo -R /mnt mkfs.ext4 p1.img",
		"eval cd /dev; mkfs.ext4 sda",
		"CDPATH=/; cd dev; mkfs.ext4 sda",
		"echo /dev/sda | xargs mkfs.ext4",
		"echo /dev/sda | xargs sudo mkfs.ext4 -F p1.img",
		"find /dev -name sda -exec mkfs.ext4 {} \\;",
		"find /dev -name sda -execdir mkfs.ext4 sda \\;",
		"find /dev -name sda -execdir sh -c 'mkfs.ext4 sda' \\;",
		"find . -exec mkfs.ext4 img-{} \\;",
		"mkfs.ext4 disk.img",
		"mkfs.ext4 d/sda",
		"mkfs.ext4 d/shm/x.img",
		"mkfs.ext4 dangling/x.img",
		"mkfs.ext4 dangling",
		"mkfs.ext4 sub",
		"mkfs.ext4 .",
		"mkfs.ext4 /proc/self/root/dev/sda",
		"ln -s /dev/sda x.img && mkfs.ext4 x.img",
		"ln -sf /dev/sda x.img; sh -c 'mkfs.ext4 x.img'",
		"mknod x.img b 8 0 && mkfs.ext4 x.img",
		"mount --bind /dev/sda x.img && mkfs.ext4 x.img",
		"cp -a disk.img y.img && mkfs.ext4 y.img",
		"mv disk.img y.img && mkfs.ext4 y.img",
		"cat <<'EOF' | sh\nmkfs.ext4 /dev/sda\nEOF",
		"cat <<'EOF' | sh\ncd /dev\nmkfs.ext4 sda\nEOF",
		"bash <<'EOF'\nmke2fs /dev/sda\nEOF",
		"python3 - <<'EOF'\nimport os # don't\nos.system('''\ncd /dev\nmkfs.ext4 sda\n''')\nEOF",
	} {
		if r, why := Classify(cmd, root); r != RiskCatastrophic {
			t.Errorf("Classify(%q) = %v (%s), want catastrophic", cmd, r, why)
		}
	}

	// The workspace rule for other writes holds for an image too.
	for _, cmd := range []string{
		"mkfs.ext4 /home/someone/x.img",
		"mke2fs ../x.img",
	} {
		want := RiskEscapes
		if cmd == "mke2fs ../x.img" {
			want = RiskCatastrophic // a .. element is not a plain path
		}
		if r, why := Classify(cmd, root); r != want {
			t.Errorf("Classify(%q) = %v (%s), want %v", cmd, r, why, want)
		}
	}

	// A terminal's input has no known directory.
	if r, _ := Classify("mkfs.ext4 p1.img", ""); r != RiskCatastrophic {
		t.Errorf("relative image from an unknown directory = %v, want catastrophic", r)
	}

	// The image is a file the line writes, so file locks see it.
	if got := WriteTargets("sudo mkfs.ext4 -q p1.img", root); !slices.Equal(got, []string{filepath.Join(root, "p1.img")}) {
		t.Errorf("WriteTargets = %q, want the image", got)
	}
}
