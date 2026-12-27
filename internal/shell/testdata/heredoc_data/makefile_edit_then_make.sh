cd /home/u/proj && python3 - <<'PY'
p='Makefile'
s=open(p).read()
s=s.replace('poweroff restart init','poweroff restart init mmaptest')
open(p,'w').write(s)
PY
make -j4 2>&1 | grep -E 'error|Error' | head -20; echo done
