// The patch reader behind the diff sheets (static/diffpatch.js): files,
// statuses, names and line numbers. Pure node, run by make md-test.
import { readFileSync } from 'fs';

const win = {};
new Function('window', readFileSync(new URL('../static/diffpatch.js', import.meta.url), 'utf8'))(win);
const { parse, unquote, hash } = win.JanetDiffPatch;

let failed = 0;
const check = (name, got, want) => {
  const ok = JSON.stringify(got) === JSON.stringify(want);
  if (!ok) failed++;
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${ok ? '' : ': ' + JSON.stringify(got)}`);
};

const patch = [
  'before turn 1 → now',
  '',
  'diff --git a/my notes.txt b/my notes.txt',
  'index 1..2 100644',
  '--- a/my notes.txt\t',
  '+++ b/my notes.txt\t',
  '@@ -1,3 +1,3 @@',
  ' keep',
  '--- a comment',
  '+++ another',
  ' end',
  'diff --git "a/t\\tb\\303\\251.go" "b/t\\tb\\303\\251.go"',
  'old mode 100644',
  'new mode 100755',
  'diff --git a/old name.txt b/new name.txt',
  'similarity index 100%',
  'rename from old name.txt',
  'rename to new name.txt',
  'diff --git a/empty b/empty',
  'new file mode 100644',
  'index 0000000..e69de29',
  'diff --git a/pic.png b/pic.png',
  'index 1..2 100644',
  'Binary files a/pic.png and b/pic.png differ',
  'diff --git a/gone b/gone',
  'deleted file mode 100644',
  '--- a/gone',
  '+++ /dev/null',
  '@@ -1 +0,0 @@',
  '-bye',
  '\\ No newline at end of file',
  'diff --git a/blob.bin b/blob.bin',
  'new file mode 100644',
  'GIT binary patch',
  'literal 3',
  'KcmZ<d0000',
  '',
  'literal 0',
  'HcmV?d00001',
  '',
  'diff --git a/src/a.js b/src/a.js',
  '--- a/src/a.js',
  '+++ b/src/a.js',
  '@@ -4,2 +4,3 @@',
  ' x',
  '+y',
  ' z',
  '@@ -20 +21 @@',
  '-old',
  '+new',
  '',
  '/checkpoints export writes this',
].join('\n');
const { lines, files } = parse(patch, '');

check('every file is found', files.map((f) => f.name),
  ['my notes.txt', 't\tbé.go', 'new name.txt', 'empty', 'pic.png', 'gone', 'blob.bin', 'src/a.js']);
check('statuses', files.map((f) => f.status), ['', '', 'renamed', 'new', '', 'deleted', 'new', '']);
check('the old name of a rename', files[2].old, 'old name.txt');
check('mode and binary', [files[1].mode, files[4].binary, files[6].binary], [true, true, true]);
check('lines that look like headers are content', [files[0].add, files[0].del, files[0].name], [1, 1, 'my notes.txt']);
check('a name with a space takes no comment', files[0].cpath, '');
check('counts', [files[5].del, files[7].add, files[7].del], [1, 2, 1]);
check('numbering', lines.filter((l) => l.path === 'src/a.js').map((l) => l.k + l.n), [' 4', '+5', ' 6', '-21', '+21']);
check('what can be commented on', lines.filter((l) => l.path === 'src/a.js').every((l) => l.ok), true);
check('the text around the files is in none', [lines[files[0].from - 1].raw, lines[files[7].to].raw], ['', '']);
check('a prefix is taken off', parse('diff --git a/sub/f b/sub/f\n--- a/sub/f\n+++ b/sub/f\n@@ -1 +1 @@\n-a\n+b', 'sub/').files[0].cpath, 'f');
const cut = parse('diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1,9 +1,9 @@\n a\n[cut here]', '');
check('a cut patch ends its file', cut.files[0].to, 5);
check('unquote', unquote('"a/q\\"\\\\\\303\\251"'), 'a/q"\\é');
check('the hash follows the text', [hash('a') === hash('a'), hash('a') === hash('b')], [true, false]);
process.exit(failed ? 1 : 0);
