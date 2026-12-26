# janetcode site

The pages published at <https://xmonader.github.io/janetcode/>: plain HTML,
one stylesheet and three small scripts. No framework, no requests to other
hosts, and no build step to view them: open `index.html` from disk.

## Editing

The `.html` files here are written by a small program, so that the header,
sidebar, footer and previous/next links exist once. Do not edit them.
Edit the text in `gen/pages/`, then from the top of the repository:

```sh
go run ./site/gen
```

and commit both. The output is committed so that the site can be read and
linked without running anything, and so that a change to it shows in review.

- A source is a `title:` line, a `desc:` line, `---`, then the body of
  `<main>`. Write a link from the top of the site as `href="@guide/install.html"`.
- The order of pages, and so the step numbers, is `sections` in `gen/main.go`.
- `<!--commands-->` becomes the slash command table, taken from
  `internal/slash`.

Blocks: `pre.sh` is typed in a shell, `pre.ask` inside janetcode, `pre.out`
is printed output (copy it from a real run), `pre.file` shows a file named
by `data-name`.

## Checks

`go test ./site/gen ./cmd/janetcode` fails when the committed pages are out
of date, when an internal link or `#fragment` leads nowhere, when a page
loads something from another host or lacks a title, description, single
`h1`, `lang` or viewport, and when the reference is missing a slash command,
a flag or a config key.

The text restates `../README.md` and `../docs/manual/`; a change in
behaviour needs a matching edit here. Cite a number only from
`../docs/benchmarks/`, and say what it measured.

## Publishing

`.github/workflows/pages.yml` deploys on a push to `master` that touches the
site, or when run by hand. The repository's Pages setting must have its
source set to "GitHub Actions".
