import sys, paramiko
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

def run(label, cmd, t=900, stream=True):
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

run("DRY RUN", "cd /opt/mnemonic-scanner/deploy && docker compose run --rm mnemonic-scanner -dir /pics -dry-run -once -state /tmp/dry.json 2>&1")
run("LIVE (real push)", "cd /opt/mnemonic-scanner/deploy && docker compose restart 2>&1 | tail -2 && sleep 6 && docker compose logs --tail 20 2>&1")
c.close()
