import sys, paramiko, textwrap
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

def run(label, cmd, t=1800):
    print(f"\n{'='*60}\n{label}\n{'='*60}", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    for line in iter(o.readline, ""): print("  " + line.rstrip(), flush=True)
    rc = o.channel.recv_exit_status()
    err = e.read().decode("utf-8","replace")
    if err.strip(): print("[stderr]", err[:600])
    print(f"[exit {rc}]")
    return rc

# write .env for THIS box (4C8G), then scan
run("configure for 4C8G", textwrap.dedent("""
    cd /opt/mnemonic-scanner/deploy
    grep -E 'TG_(BOT_TOKEN|CHAT_ID)' .env > /tmp/keep.txt 2>/dev/null || true
    cat /tmp/keep.txt > .env
    cat >> .env <<'EOF'
SCAN_INTERVAL=5m
SCAN_CONCURRENCY=3
STATE_PATH=/state/state.json
PIC_DIR=/data/pics
ARCHIVE_HOST_DIR=/data/archive
ARCHIVE_ON=true
RETAIN_DAYS=2
PRUNE_EVERY=1h
DIGEST_SIZE=20
DIGEST_INTERVAL=10m
TZ=Asia/Singapore
MEM_LIMIT=4g
CPU_LIMIT=3.5
EOF
chmod 600 .env
sed -E 's/(TG_BOT_TOKEN=).*/\\1***/' .env | head -20
"""))

run("concurrent scan (conc=3, cpu=3.5)", textwrap.dedent("""
    cd /opt/mnemonic-scanner/deploy
    rm -f /tmp/conc.json
    time docker compose run --rm mnemonic-scanner \
      -dir /pics -dry-run -once -state /tmp/conc.json 2>&1 \
      | grep -vE '^ Container|Creating|Created'
"""), t=1800)
c.close()
