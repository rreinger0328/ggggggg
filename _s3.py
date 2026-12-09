import sys, os, paramiko, textwrap
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

SRC = r"D:\dsh\menhu\mnemonic-scanner\_sample3.png"
sftp = c.open_sftp()
sftp.put(SRC, "/data/pics/sample3.png")
sftp.close()
print("uploaded sample3.png")

def run(label, cmd, t=900):
    print(f"\n{'='*58}\n{label}\n{'='*58}", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    for line in iter(o.readline, ""): print("  " + line.rstrip(), flush=True)
    rc = o.channel.recv_exit_status()
    err = e.read().decode("utf-8","replace")
    if err.strip(): print("[stderr]", err[:600])
    print(f"[exit {rc}]")
    return rc

run("full pipeline scan", textwrap.dedent("""
    cd /opt/mnemonic-scanner/deploy
    time docker compose run --rm mnemonic-scanner \
      -dir /pics -dry-run -once -state /tmp/s3.json 2>&1 | grep -E 'pending|HIT|clean|done|词|词组'
    rm -f /tmp/s3.json
"""))
c.close()
