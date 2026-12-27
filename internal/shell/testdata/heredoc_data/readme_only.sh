cd /home/u/proj && python3 - <<'PY'
p='README.md'
s=open(p).read()
s=s.replace('''- filesystem tests''','''- filesystem tests
  `readlink`, `init`, `poweroff`, `restart`, `mmaptest`, `permtest`, `kerneltest`''')
open(p,'w').write(s)
PY
