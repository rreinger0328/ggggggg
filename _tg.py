import sys, paramiko, re
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

# Read .env, mask token but show shape
i,o,e = c.exec_command("cat /opt/mnemonic-scanner/deploy/.env", timeout=60)
env = o.read().decode("utf-8","replace")
tok = ""
chat = ""
for line in env.splitlines():
    if line.startswith("TG_BOT_TOKEN="):
        tok = line.split("=",1)[1].strip()
    if line.startswith("TG_CHAT_ID="):
        chat = line.split("=",1)[1].strip()

print(f"token length: {len(tok)}")
print(f"token shape : {tok[:10]}...{tok[-4:] if len(tok)>14 else ''}")
print(f"has colon   : {':' in tok}   (Telegram bot tokens are '<digits>:<hash>')")
print(f"chat id     : {chat}")
print()

# Ask Telegram directly what it thinks of this token.
i,o,e = c.exec_command(
    f"curl -sS -m 15 -w '\\nHTTP:%{{http_code}}\\n' 'https://api.telegram.org/bot{tok}/getMe' 2>&1", timeout=60)
print("=== getMe ===")
print(o.read().decode("utf-8","replace"))
print(e.read().decode("utf-8","replace")[:500])
c.close()
