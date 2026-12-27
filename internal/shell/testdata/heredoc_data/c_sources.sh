cd /home/u/proj && python3 - <<'PY'
import os
files = {}
files['user/bin/shutdown.c'] = r'''#include "ulibc.h"
int main(void) { printf("powering off, exec nothing\n"); return 0; }
'''
files['user/bin/reboot.c'] = r'''#include "ulibc.h"
int main(void) { return 0; } /* orphans respawn */
'''
for p, s in files.items():
	open(p, 'w').write(s)
PY
echo done
