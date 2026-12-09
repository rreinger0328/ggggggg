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

# put all three samples back and rescan from scratch
run("setup + scan all three", textwrap.dedent("""
    set -e
    mkdir -p /data/pics
    cp /data/archive/*/sample3.png /data/pics/ 2>/dev/null || true
    cp /data/archive/*/photo_new.png /data/pics/ 2>/dev/null || true
    cp /data/archive/*/photo_test.jpg /data/pics/ 2>/dev/null || true
    ls /data/pics/
    echo "--- scanning ---"
    cd /opt/mnemonic-scanner/deploy
    rm -f /tmp/all.json
    docker compose run --rm mnemonic-scanner \
      -dir /pics -dry-run -once -state /tmp/all.json 2>&1 | grep -vE '^ Container|Creating|Created'
"""), t=1800)
c.close()
