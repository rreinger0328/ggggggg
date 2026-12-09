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
    rc = o.channel.recv_exit_status()
    err = e.read().decode("utf-8","replace")
    if err.strip(): print("[stderr]", err[:400])
    print(f"[exit {rc}]")

# Show which OCR pass produced the hit: run each PSM on the raw image.
run("raw OCR per PSM (sample3)", textwrap.dedent("""
    mkdir -p /tmp/s3d && cp /data/archive/*/sample3.png /tmp/s3d/ 2>/dev/null
    docker run --rm -v /tmp/s3d:/d -w /d --entrypoint sh ghcr.io/rreinger0328/ggggggg:latest -c '
      for p in 6 4 11; do echo "### PSM $p"; tesseract sample3.png stdout -l eng --psm $p 2>/dev/null | grep -iE "lazy|broom|announce|jelly" ; done
    '
"""))

run("compare: photo_new raw OCR", textwrap.dedent("""
    mkdir -p /tmp/s2d && cp /data/archive/*/photo_new.png /tmp/s2d/ 2>/dev/null
    docker run --rm -v /tmp/s2d:/d -w /d --entrypoint sh ghcr.io/rreinger0328/ggggggg:latest -c '
      for p in 6 4 11; do echo "### PSM $p"; tesseract photo_new.png stdout -l eng --psm $p 2>/dev/null | grep -iE "lazy|broom|announce|jelly" ; done
    '
"""))
c.close()
