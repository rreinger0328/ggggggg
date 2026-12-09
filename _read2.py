import sys, paramiko, json
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)
i,o,e = c.exec_command("cd /opt/mnemonic-scanner/deploy && grep TG_BOT_TOKEN .env | cut -d= -f2", timeout=60)
tok = o.read().decode().strip()
i,o,e = c.exec_command(f"curl -sS -m 15 'https://api.telegram.org/bot{tok}/getUpdates?limit=10' 2>&1", timeout=60)
data = json.loads(o.read().decode("utf-8","replace"))
res = data.get("result", [])
print(f"updates returned: {len(res)}")
for r in res[-2:]:
    m = r.get("message") or r.get("edited_message") or {}
    if not m:
        continue
    print(f"--- message_id={m.get('message_id')} ---")
    print((m.get("text") or "")[:800])
    print()
c.close()
