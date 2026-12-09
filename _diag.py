import sys, paramiko, textwrap
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

def run(label, cmd, t=600):
    print(f"\n{'='*58}\n{label}\n{'='*58}", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    for line in iter(o.readline, ""): print("  " + line.rstrip(), flush=True)
    print(f"[exit {o.channel.recv_exit_status()}]")

run("what is the resident container doing", "cd /opt/mnemonic-scanner/deploy && docker compose logs --tail 8; echo '--- stats ---'; docker stats --no-stream --format '{{.Name}} CPU={{.CPUPerc}} MEM={{.MemUsage}}'")
run("top processes", "ps aux --sort=-%cpu | head -6")

run("stop resident container, retest concurrent", textwrap.dedent("""
    cd /opt/mnemonic-scanner/deploy
    docker compose down >/dev/null 2>&1
    sleep 2
    echo '--- load after stop ---'; uptime
    rm -f /tmp/c2.json
    time docker compose run --rm -e SCAN_CONCURRENCY=3 mnemonic-scanner \
      -dir /pics -dry-run -once -state /tmp/c2.json 2>&1 \
      | grep -vE '^ Container|Creating|Created'
"""), t=900)
c.close()
