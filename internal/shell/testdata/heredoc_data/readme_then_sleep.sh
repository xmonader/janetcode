cd /home/u/proj && python3 - <<'PY'
p='README.md'
s=open(p).read()
s=s.replace('''  `umount`, `df`, `chmod`, `truncate`, `sync`, `init`, `poweroff`, `restart`''','''- execve, filesystem, job control
  `umount`, `df`, `chmod`, `truncate`, `sync`, `ln`, `init`, `poweroff`, `restart`, `mmaptest`,
  `permtest`''')
open(p,'w').write(s)
PY
sleep 100; tail -15 /tmp/runtests.log
