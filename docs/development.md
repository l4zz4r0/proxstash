# Development

You need the Go version named in `go.mod`, or later. Libraries are in `vendor/`, so no network is needed.

    go run . -dir /tmp/try      # data kept apart from your own
    go test ./...
    go vet ./...

Options: `-background` (no window), `-print-url` (print the address), `-dir` (data folder), `-version`.

## Releasing

Update `CHANGELOG.md`, then push a tag such as `v2.1.0`. The *Release* workflow tests, builds every package and creates a draft release to review and publish.

To build one by hand:

    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=2.1.0" -o proxstash .

For Windows add `-H windowsgui` to the linker flags.

## Rules

- On hosts, only programs that Proxmox already includes, and no files left behind.
- Only `remote.Restorer` writes to a host. A kind of file is allowed in `engine/rules.go` only if a mistake with it cannot cut the host off.
- Every value placed in a remote script goes through `remote.Quote`.
- A failure must never cause good copies to be deleted.
- No secrets in API answers, logs or history. The only exception is `job/passphrase`, at the user's request.
- In the interface, text is inserted with `h()`, never with `innerHTML`.

## Languages

Texts in the code are in English and go through `i18n.T`, `i18n.New`, `i18n.Errorf` or, in the interface, `L()`. For a new language, add a file such as `de.json` next to `internal/i18n/it.json`. `go test ./internal/i18n` reports missing or unused texts. Try one with `PROXSTASH_LANG=it go run .`.

## Adding a destination

Implement `Store` in `internal/dest`, add the case in `dest.Open`, the fields in `model.Dest` and the form in `destForm` (`internal/web/ui/app.js`). An interrupted write must not leave a file with its final name.

## SMB library

ProxStash uses `cloudsoda/go-smb2`. Do not switch to `hirochachacha/go-smb2` v1: it is unmaintained and affected by GO-2026-5051.
