import sys, os, paramiko, textwrap
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
TAR = os.path.join(os.environ["TEMP"], "ms-src.tar.gz")
DEST = "/opt/mnemonic-scanner"
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)
sftp = c.open_sftp(); sftp.put(TAR, "/tmp/ms-src.tar.gz"); sftp.close()

def run(label, cmd, t=2400):
    print(f"\n{'='*56}\n{label}\n{'='*56}", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    for line in iter(o.readline, ""): print("  " + line.rstrip(), flush=True)
    rc = o.channel.recv_exit_status()
    err = e.read().decode("utf-8","replace")
    if err.strip(): print("[stderr]", err[:600])
    print(f"[exit {rc}]")

run("unpack", f"set -e; cd /opt && rm -rf .old && mv mnemonic-scanner .old; mkdir -p {DEST}; tar xzf /tmp/ms-src.tar.gz -C {DEST}; cp -a .old/deploy/.env {DEST}/deploy/.env; rm -f /tmp/ms-src.tar.gz; echo OK")
run("rebuild", f"cd {DEST}/deploy && set -o pipefail && docker compose build --no-cache 2>&1 | tail -4")

run("real push with new format", textwrap.dedent("""
    set -e
    rm -rf /data/pics/*; mkdir -p /data/pics
    cp /data/archive/*/sample3.png   /data/pics/
    cp /data/archive/*/photo_new.png /data/pics/
    cp /data/archive/*/photo_test.jpg /data/pics/
    cd /opt/mnemonic-scanner/deploy
    rm -f /tmp/fmt.json
    docker compose run --rm mnemonic-scanner \
      -dir /pics -once -state /tmp/fmt.json -concurrency 1 \
      -digest-size 10 -digest-interval 1s 2>&1 \
      | grep -vE '^ Container|Creating|Created'
"""), t=600)
c.close()
