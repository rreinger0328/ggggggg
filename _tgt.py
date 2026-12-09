import sys, paramiko
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

TOKEN = "9234411250:AAGdX6WfvA13E1HyqK9zjfcnNTaAs7siYAM"
CHAT = "8610683226"
print(f"token length: {len(TOKEN)}, has colon: {':' in TOKEN}")

# Test the token directly against Telegram before touching any config.
i,o,e = c.exec_command(
    "curl -sS -m 15 -w '\\nHTTP:%{http_code}\\n' "
    f"'https://api.telegram.org/bot{TOKEN}/getMe' 2>&1", timeout=60)
print("=== getMe ===")
print(o.read().decode("utf-8","replace"))
err = e.read().decode("utf-8","replace")
if err.strip(): print("[stderr]", err[:400])
c.close()
