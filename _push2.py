import sys, paramiko, textwrap
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

TOKEN = "9234411250:AAGdX6WfvA13E1HyqK9zjfcnNTaAs7siYAM"
CHAT = "8610683226"

def run(label, cmd, t=900):
    print(f"\n{'='*58}\n{label}\n{'='*58}", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    for line in iter(o.readline, ""): print("  " + line.rstrip(), flush=True)
    rc = o.channel.recv_exit_status()
    err = e.read().decode("utf-8","replace")
    if err.strip(): print("[stderr]", err[:400])
    print(f"[exit {rc}]")

# Rewrite .env with the working token, concurrency 1 (option C, serial).
run("update .env", textwrap.dedent(f"""
    cd /opt/mnemonic-scanner/deploy
    cat > .env <<'EOF'
TG_BOT_TOKEN={TOKEN}
TG_CHAT_ID={CHAT}
SCAN_INTERVAL=5m
SCAN_CONCURRENCY=1
STATE_PATH=/state/state.json
PIC_DIR=/data/pics
ARCHIVE_HOST_DIR=/data/archive
ARCHIVE_ON=true
RETAIN_DAYS=2
PRUNE_EVERY=1h
DIGEST_SIZE=2
DIGEST_INTERVAL=2m
TZ=Asia/Singapore
MEM_LIMIT=4g
CPU_LIMIT=3.5
EOF
    chmod 600 .env
    grep -E 'TG_|CONCURRENCY|DIGEST' .env | sed -E 's/(TG_BOT_TOKEN=)[0-9]+:.*/\\1<redacted>/'
"""))

# Real push: dry-run OFF, concurrency 1, small digest so it flushes fast.
run("real scan + push", textwrap.dedent("""
    set -e
    rm -rf /data/pics/*; mkdir -p /data/pics
    cp /data/archive/*/sample3.png   /data/pics/
    cp /data/archive/*/photo_new.png /data/pics/
    cp /data/archive/*/photo_test.jpg /data/pics/
    ls -1 /data/pics/
    cd /opt/mnemonic-scanner/deploy
    rm -f /tmp/real.json
    time docker compose run --rm -e SCAN_CONCURRENCY=1 mnemonic-scanner \
      -dir /pics -once -state /tmp/real.json -digest-size 1 -digest-interval 1s 2>&1 \
      | grep -vE '^ Container|Creating|Created'
"""), t=900)
c.close()
