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

def run(label, cmd, t=60):
    print(f"\n=== {label} ===", flush=True)
    i,o,e = c.exec_command(cmd, timeout=t)
    out = o.read().decode("utf-8","replace")
    err = e.read().decode("utf-8","replace")
    print(out.rstrip())
    if err.strip(): print("[stderr]", err[:300])

run("sendMessage test", 
    f"curl -sS -m 20 -w '\\nHTTP:%{{http_code}}' "
    f"-d 'chat_id={CHAT}' -d 'text=mnemonic-scanner 联通测试' "
    f"'https://api.telegram.org/bot{TOKEN}/sendMessage' 2>&1")
c.close()
