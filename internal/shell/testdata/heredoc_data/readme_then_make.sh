cd /home/u/proj && python3 - <<'PY'
p='README.md'
s=open(p).read()
s=s.replace('''- Userland: `sh`, `ls`''','''- Userland: `sh`, `ls`, fork/execve, filesystems, `mount`,
  `umount`, `df`, `chmod`, `truncate`, `sync`, `init`, `poweroff`, `restart`''')
open(p,'w').write(s)
PY
make -j4 2>&1 | grep -E 'error|Error'; ls -la build/deepnix.iso
