import sys, paramiko, textwrap
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

def run(label, cmd, t=900):
    print(f"\n{'='*58}\n{label}\n{'='*58}", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    for line in iter(o.readline, ""): print("  " + line.rstrip(), flush=True)
    rc = o.channel.recv_exit_status()
    err = e.read().decode("utf-8","replace")
    if err.strip(): print("[stderr]", err[:400])
    print(f"[exit {rc}]")

# Is there a stale container still holding CPU?
run("running containers + load", "docker ps --format '{{.Names}} {{.Status}}'; echo '--- load ---'; uptime; echo '--- tesseract procs ---'; ps aux | grep -c '[t]esseract'")

run("sequential scan through our binary (conc=1)", textwrap.dedent("""
    cd /opt/mnemonic-scanner/deploy
    rm -f /tmp/seq.json
    time docker compose run --rm -e SCAN_CONCURRENCY=1 mnemonic-scanner \
      -dir /pics -dry-run -once -state /tmp/seq.json 2>&1 \
      | grep -vE '^ Container|Creating|Created'
"""), t=900)
c.close()
