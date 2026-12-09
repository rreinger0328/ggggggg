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
print("uploaded")

def run(label, cmd, t=2400):
    print(f"\n{'='*58}\n{label}\n{'='*58}", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    for line in iter(o.readline, ""): print("  " + line.rstrip(), flush=True)
    rc = o.channel.recv_exit_status()
    err = e.read().decode("utf-8","replace")
    if err.strip(): print("[stderr]", err[:800])
    print(f"[exit {rc}]")
    return rc

run("unpack", f"set -e; cd /opt && rm -rf mnemonic-scanner.bak3 && mv mnemonic-scanner mnemonic-scanner.bak3; mkdir -p {DEST}; tar xzf /tmp/ms-src.tar.gz -C {DEST}; cp -a mnemonic-scanner.bak3/deploy/.env {DEST}/deploy/.env 2>/dev/null || true; rm -f /tmp/ms-src.tar.gz; echo '--- build check ---'; cd {DEST} && go vet ./... 2>&1 | head -5 && echo VET_OK")
run("rebuild", f"cd {DEST}/deploy && set -o pipefail && docker compose build --no-cache 2>&1 | tail -6")
c.close()
