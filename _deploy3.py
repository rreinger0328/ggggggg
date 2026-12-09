import sys, os, paramiko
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

sftp = c.open_sftp()
sftp.put(TAR, "/tmp/ms-src.tar.gz")
sftp.close()
print("uploaded archive")

def run(label, cmd, t=2400, stream=True):
    print(f"\n{'='*60}\n{label}\n{'='*60}", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    if stream:
        for line in iter(o.readline, ""):
            print("  " + line.rstrip(), flush=True)
        rc = o.channel.recv_exit_status()
        print(f"[exit {rc}]")
        return rc
    out=o.read().decode("utf-8","replace"); err=e.read().decode("utf-8","replace")
    rc=o.channel.recv_exit_status()
    if out.strip(): print(out.rstrip())
    if err.strip(): print("[stderr]", err.strip()[:800])
    print(f"[exit {rc}]")
    return rc

run("unpack", f"set -e; mkdir -p {DEST}; cd {DEST}; cp -a deploy/.env /tmp/k.env 2>/dev/null || true; tar xzf /tmp/ms-src.tar.gz -C {DEST}; cp -a /tmp/k.env deploy/.env 2>/dev/null || true; rm -f /tmp/k.env /tmp/ms-src.tar.gz; ls -1 {DEST}; test -f {DEST}/internal/scanner/preprocess.go && echo PREPROCESS_OK")

run("rebuild --no-cache", f"cd {DEST}/deploy && set -o pipefail && docker compose build --no-cache 2>&1 | tail -12")
c.close()
