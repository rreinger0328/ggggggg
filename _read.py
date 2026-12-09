import sys, paramiko, json
if sys.platform == "win32":
    try: sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception: pass
c = paramiko.SSHClient()
c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
c.connect("191.40.4.55", username="root", key_filename=r"D:\test",
          timeout=25, banner_timeout=30, auth_timeout=30,
          look_for_keys=False, allow_agent=False)

i,o,e = c.exec_command(
    "cd /opt/mnemonic-scanner/deploy && grep TG_BOT_TOKEN .env | cut -d= -f2", timeout=60)
tok = o.read().decode().strip()

# Read back what Telegram stored, which proves parse_mode was accepted.
i,o,e = c.exec_command(
    f"curl -sS -m 15 'https://api.telegram.org/bot{tok}/getUpdates?limit=3' 2>&1", timeout=60)
raw = o.read().decode("utf-8","replace")
try:
    data = json.loads(raw)
    print("ok:", data.get("ok"))
    for r in data.get("result", [])[-3:]:
        m = r.get("message", {})
        print(f"--- msg {m.get('message_id')} ---")
        txt = m.get("text", "")
        print(txt[:600])
except Exception as ex:
    print("parse failed:", ex)
    print(raw[:600])
c.close()
