#!/usr/bin/env bash
# Harness for login.sh: stubs docker, feeds it a token, asserts behaviour.
set -uo pipefail

SRC="$1"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

pass=0
fail=0
ok()   { echo "  PASS: $1"; pass=$((pass+1)); }
bad()  { echo "  FAIL: $1"; fail=$((fail+1)); }

# Fake docker. `login` reads a token from stdin and checks it.
cat > "$WORK/docker" <<'EOS'
#!/usr/bin/env bash
if [ "$1" = "login" ]; then
  echo "ARGV:$*"
  tok=$(cat)
  printf 'TOKEN_SEEN:%s\n' "$tok"
  if [ "$tok" = "ghp_GOODTOKEN" ]; then
    echo "Login Succeeded"
    exit 0
  fi
  echo "unauthorized" >&2
  exit 1
fi
if [ "$1" = "manifest" ]; then
  exit 0
fi
exit 0
EOS
chmod +x "$WORK/docker"
export PATH="$WORK:$PATH"
export GHCR_USER=rreinger0328

echo "== 1: good token logs in"
out=$(printf 'ghp_GOODTOKEN\n' | bash "$SRC" 2>&1)
rc=$?
[ $rc -eq 0 ] && ok "exit 0" || bad "exit $rc"
grep -q "ARGV:login ghcr.io -u rreinger0328 --password-stdin" <<<"$out" \
  && ok "uses --password-stdin, not -p" || bad "wrong login args: $out"
grep -q "TOKEN_SEEN:ghp_GOODTOKEN" <<<"$out" && ok "token reached docker on stdin" || bad "token not on stdin"
grep -q "Logged in" <<<"$out" && ok "reports success" || bad "no success message"

echo "== 2: token is not echoed back to the operator"
# The prompt line must not contain the secret anywhere in visible output.
if grep -q "ghp_GOODTOKEN" <<<"$(printf 'ghp_GOODTOKEN\n' | bash "$SRC" 2>&1 | grep -v TOKEN_SEEN)"; then
  bad "token leaked into visible output"
else
  ok "token never printed"
fi

echo "== 3: bad token exits non-zero"
printf 'ghp_BAD\n' | bash "$SRC" >/dev/null 2>&1
[ $? -ne 0 ] && ok "fails on rejected token" || bad "accepted a bad token"

echo "== 4: empty token exits non-zero"
printf '\n' | bash "$SRC" >/dev/null 2>&1
[ $? -ne 0 ] && ok "fails on empty token" || bad "accepted empty token"

echo "== 5: missing docker is reported"
ENV_PATH="$PATH"
out=$(printf 'ghp_GOODTOKEN\n' | env PATH=/nonexistent bash "$SRC" 2>&1)
rc=$?
[ $rc -ne 0 ] && ok "fails without docker" || bad "ran without docker"

echo
echo "pass=$pass fail=$fail"
[ $fail -eq 0 ]
