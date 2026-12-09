import sys, paramiko
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

def run(label, cmd, t=1800):
    print(f"\n{'='*62}\n{label}\n{'='*62}", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    for line in iter(o.readline, ""):
        print("  " + line.rstrip(), flush=True)
    rc = o.channel.recv_exit_status()
    err = e.read().decode("utf-8","replace")
    if err.strip(): print("[stderr]", err[:1200])
    print(f"[exit {rc}]")
    return rc

# fresh state each run so every image is processed
run("SCAN both images (dry-run)", 
    "cd /opt/mnemonic-scanner/deploy && rm -f /tmp/d.json && "
    "docker compose run --rm mnemonic-scanner -dir /pics -dry-run -once -state /tmp/d.json 2>&1")
c.close()
