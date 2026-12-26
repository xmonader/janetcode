// The page is served at / for the session janetcode was started with, and
// at /s/<n>/ for a live session started beside it (live.go proxies that
// prefix to a second process). Everything the page asks for belongs to the
// session it shows, so the prefix goes in front of it here. /api/live is
// the exception: the list of live sessions is the front process's, whatever
// page asks. Static files are the same in every process and stay at /.
(function (global) {
  "use strict";
  const m = global.location.pathname.match(/^\/s\/(\d+)\//);
  const base = m ? "/s/" + m[1] : "";
  global.JanetBase = base;
  global.JanetPath = (p) => (/^\/api\/live($|[/?])/.test(p) ? p : base + p);
  if (!base) return;
  const plain = global.fetch.bind(global);
  global.fetch = (input, init) =>
    plain(typeof input === "string" && input.startsWith("/") ? global.JanetPath(input) : input, init);
})(window);
