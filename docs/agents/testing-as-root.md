# Running the tests as root

`make test` needs a non-root user. As root, `sandbox nono` denies everything and
file permissions don't apply, so many tests fail and the permission tests are
skipped. This is the usual case in a cloud container, where the session runs as
root. Don't accept those failures or skips: run the suite as a throwaway user.

Run this from the repo root, and again after every change:

```sh
U=/home/shizotest
id shizotest >/dev/null 2>&1 || useradd -m shizotest

# A copy the user owns, with uncommitted changes and the .git the review map test reads.
rm -rf "$U/shizo" && cp -a . "$U/shizo"
GOMODCACHE="$U/mod" go mod download
chown -R shizotest: "$U"

NODE="$(dirname "$(readlink -f "$(command -v node)")")"
(cd "$U/shizo" && setpriv --reuid=shizotest --regid=shizotest --init-groups --no-new-privs \
  env -i HOME="$U" USER=shizotest PATH="$(go env GOROOT)/bin:$NODE:/usr/bin:/bin" \
  GOMODCACHE="$U/mod" GOPROXY=off GOTOOLCHAIN=local \
  sh -c 'make test && ! go test -count=1 -v ./... | grep -e "--- SKIP"')
```

It exits 0 only if every test passed and none was skipped; skipped tests are listed
as `--- SKIP` lines.

- `setpriv` only drops rights, so it needs neither `su` nor `sudo`.
- `env -i` keeps the session's variables, such as `NONO_CAP_FILE`, out of the tests.
- Without `node`, the extension tests are skipped.
- `cp -a` needs a normal checkout. In a Git worktree, `.git` is only a pointer to a
  folder the user can't use, so the review map test is skipped. Replace the `cp`
  with a clone that gets your uncommitted changes:

  ```sh
  git add -A && git clone . "$U/shizo" &&
    git diff --cached --binary | git -C "$U/shizo" apply --index --allow-empty
  ```

The user and its files exist only in that container. To remove them, run
`userdel -r shizotest`.
