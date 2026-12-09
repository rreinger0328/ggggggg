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

# Raw tesseract timing per PSM, sequential, no container CPU limit.
run("tesseract timing per PSM (sequential)", textwrap.dedent("""
    docker run --rm -v /data/pics:/d -w /d --entrypoint sh ghcr.io/rreinger0328/ggggggg:latest -c '
      for f in sample3.png photo_test.jpg photo_new.png; do
        echo "##### $f"
        for p in 6 4 11; do
          s=$(date +%s%N)
          timeout 120 tesseract "$f" stdout -l eng --psm $p >/dev/null 2>&1
          rc=$?
          e=$(date +%s%N)
          echo "  psm$p: $(( (e-s)/1000000 ))ms rc=$rc"
        done
      done
    '
"""), t=900)
c.close()
