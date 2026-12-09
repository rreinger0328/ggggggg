#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
mnemonic-scanner 一键部署脚本

在本机（Windows / Linux / macOS）运行，通过 SSH 把服务部署到远程服务器。
本地只需要 Python 3.8+ 和 paramiko：

    pip install paramiko

用法：

    python deploy.py

按提示依次输入，或者一次性用环境变量：

    python deploy.py --host 191.40.4.50 --user root --password 'xxx' \
                     --gh-token ghp_xxx --tg-token 123:ABC --tg-chat 456

安全约定：
- 密码用 getpass 读取，不回显、不进 shell history。
- .env 通过 SFTP 写入并 chmod 600，内容不会回显到终端。
- clone 完成后把 git remote 改回无凭据 URL，token 不留在服务器上。
- 本文件不含任何密钥，可以安全分发。

退出码：0 成功，非 0 失败（可直接用于 CI 判断）。
"""

import argparse
import getpass
import os
import shlex
import sys
import textwrap
import time

try:
    import paramiko
except ImportError:
    sys.exit("缺少 paramiko，请先执行：pip install paramiko")

# Windows 终端默认 GBK，中文会变乱码。改成 UTF-8；老终端不支持就忽略。
if sys.platform == "win32":
    try:
        sys.stdout.reconfigure(encoding="utf-8", errors="replace")
        sys.stderr.reconfigure(encoding="utf-8", errors="replace")
    except (AttributeError, OSError):
        os.environ.setdefault("PYTHONIOENCODING", "utf-8")

# ---------------------------------------------------------------- 默认配置

DEFAULT_HOST = "191.40.4.50"
DEFAULT_USER = "root"
DEFAULT_PIC_DIR = "/data/pics"
DEFAULT_INTERVAL = "5m"
DEFAULT_CONCURRENCY = "4"

GIT_OWNER = "rreinger0328"
GIT_REPO = "ggggggg"
DEST = "/opt/mnemonic-scanner"

# ---------------------------------------------------------------- 终端输出

class C:
    OK = "\033[92m"
    WARN = "\033[93m"
    ERR = "\033[91m"
    DIM = "\033[2m"
    B = "\033[1m"
    END = "\033[0m"
    if os.name == "nt" and not os.environ.get("WT_SESSION"):
        OK = WARN = ERR = DIM = B = END = ""


def say(msg):
    print(msg, flush=True)


def step(n, total, msg):
    say(f"\n{C.B}[{n}/{total}]{C.END} {msg}")


def ok(msg):
    say(f"  {C.OK}✓{C.END} {msg}")


def warn(msg):
    say(f"  {C.WARN}!{C.END} {msg}")


def err(msg):
    say(f"  {C.ERR}✗{C.END} {msg}")


def dim(msg):
    say(f"  {C.DIM}{msg}{C.END}")


# ---------------------------------------------------------------- 交互输入

def ask(prompt, default=None, secret=False, required=True):
    """读一个值。secret 用 getpass，不回显。"""
    suffix = f" [{default}]" if default and not secret else ""
    while True:
        try:
            if secret:
                val = getpass.getpass(f"{prompt}: ")
            else:
                val = input(f"{prompt}{suffix}: ").strip()
        except (EOFError, KeyboardInterrupt):
            say("\n已取消。")
            sys.exit(1)

        if not val and default:
            val = default
        if val or not required:
            return val
        say("  该值必填。")


def confirm(prompt, default=True):
    hint = "Y/n" if default else "y/N"
    try:
        v = input(f"{prompt} [{hint}]: ").strip().lower()
    except (EOFError, KeyboardInterrupt):
        return default
    if not v:
        return default
    return v in ("y", "yes", "是", "1")


# ---------------------------------------------------------------- SSH

def connect(cfg):
    """建连。失败时给出可操作的原因，而不是抛裸异常。"""
    c = paramiko.SSHClient()
    c.set_missing_host_key_policy(paramiko.AutoAddPolicy())

    kw = dict(
        hostname=cfg["host"],
        username=cfg["user"],
        port=cfg["port"],
        timeout=20,
        banner_timeout=25,
        auth_timeout=25,
        look_for_keys=False,
        allow_agent=False,
    )
    if cfg.get("key"):
        kw["key_filename"] = cfg["key"]
    else:
        kw["password"] = cfg["password"]

    try:
        c.connect(**kw)
        return c
    except paramiko.AuthenticationException:
        err(f"认证失败：{cfg['user']}@{cfg['host']}")
        say(textwrap.dedent("""
            可能的原因：
              1. 密码不对 —— 先在本机手动试一次：ssh {u}@{h}
              2. 服务器禁止密码登录（PasswordAuthentication no）
                 这种必须改用密钥：--key ~/.ssh/id_rsa
              3. root 禁止密码登录（PermitRootLogin prohibit-password）
                 换一个普通用户，或改 /etc/ssh/sshd_config
        """).format(u=cfg["user"], h=cfg["host"]))
        sys.exit(2)
    except paramiko.SSHException as e:
        err(f"SSH 协议错误：{e}")
        sys.exit(3)
    except OSError as e:
        err(f"连不上 {cfg['host']}:{cfg['port']} —— {e}")
        sys.exit(4)


def exec_cmd(c, cmd, timeout=900, stream=False):
    """执行命令，返回 (rc, stdout, stderr)。stream=True 时边跑边打。"""
    stdin, stdout, stderr = c.exec_command(cmd, timeout=timeout, get_pty=False)

    if stream:
        out_parts, err_parts = [], []
        for line in iter(stdout.readline, ""):
            out_parts.append(line)
            print("  " + line.rstrip(), flush=True)
        e = stderr.read().decode("utf-8", "replace")
        if e.strip():
            err_parts.append(e)
        rc = stdout.channel.recv_exit_status()
        return rc, "".join(out_parts), "".join(err_parts)

    out = stdout.read().decode("utf-8", "replace")
    e = stderr.read().decode("utf-8", "replace")
    rc = stdout.channel.recv_exit_status()
    return rc, out, e


def show(rc, out, e, streamed=False):
    if not streamed:
        if out.strip():
            for line in out.rstrip().splitlines():
                print("  " + line)
        if e.strip():
            for line in e.rstrip().splitlines()[:30]:
                print(f"  {C.DIM}{line}{C.END}")


# ---------------------------------------------------------------- 部署步骤

TOTAL = 8


def preflight(cfg):
    step(1, TOTAL, "预检：系统 / 架构 / 磁盘 / 网络")
    c = connect(cfg)
    cmd = (
        "set -e; "
        "cat /etc/os-release 2>/dev/null | grep -E '^(NAME|VERSION)=' | head -2; "
        "echo ARCH=$(uname -m); "
        "echo DISK=$(df -h / | tail -1 | awk '{print $4\" free\"}'); "
        "echo MEM=$(free -m 2>/dev/null | awk '/Mem:/{print $7\" MB avail\"}'); "
        "command -v curl >/dev/null && echo CURL=yes || echo CURL=no; "
        "command -v git  >/dev/null && echo GIT=yes  || echo GIT=no; "
        "command -v docker >/dev/null && echo DOCKER=$(docker --version) || echo DOCKER=no"
    )
    rc, out, e = exec_cmd(c, cmd)
    show(rc, out, e)
    if rc != 0:
        err("预检失败，检查上面的输出。")
        c.close()
        sys.exit(5)
    return c


def step_docker(c):
    step(2, TOTAL, "安装 / 检查 Docker")
    probe = "command -v docker >/dev/null && docker compose version >/dev/null 2>&1 && echo READY || echo NEED"
    rc, out, _ = exec_cmd(c, probe)
    if "READY" in out:
        rc, out, e = exec_cmd(c, "docker --version; docker compose version | head -1")
        show(rc, out, e)
        ok("Docker 与 compose 插件已就绪")
        return

    warn("Docker 或 compose 插件缺失，开始安装")
    install = textwrap.dedent("""
        set -e
        export DEBIAN_FRONTEND=noninteractive
        if command -v apt-get >/dev/null 2>&1; then
          apt-get update -qq
          apt-get install -y -qq docker.io docker-compose-plugin git curl ca-certificates
        elif command -v dnf >/dev/null 2>&1; then
          dnf install -y -q docker docker-compose-plugin git curl ca-certificates
        elif command -v yum >/dev/null 2>&1; then
          yum install -y -q docker docker-compose-plugin git curl ca-certificates
        else
          echo "unsupported distro: no apt/dnf/yum" >&2
          exit 1
        fi
        systemctl enable --now docker 2>/dev/null || true
        docker --version
    """)
    rc, out, e = exec_cmd(c, install, timeout=1200, stream=True)
    if rc != 0:
        err("Docker 安装失败")
        show(rc, out, e, streamed=True)
        sys.exit(6)
    ok("Docker 安装完成")


def step_source(c, cfg):
    step(3, TOTAL, "拉取代码（私有仓库）")
    token = cfg["gh_token"]
    url_auth = f"https://{token}@github.com/{GIT_OWNER}/{GIT_REPO}.git"
    url_clean = f"https://github.com/{GIT_OWNER}/{GIT_REPO}.git"

    # 已有的仓库先确认 origin 指向正确，再更新。
    cmd = textwrap.dedent(f"""
        set -e
        if [ -d {DEST}/.git ]; then
          cd {DEST}
          git remote set-url origin {shlex.quote(url_auth)}
          git fetch --all -q
          git reset --hard origin/main -q
        else
          rm -rf {DEST}
          git clone {shlex.quote(url_auth)} {DEST}
        fi
        cd {DEST}
        git remote set-url origin {shlex.quote(url_clean)}
        echo COMMIT=$(git rev-parse --short HEAD)
        echo MSG=$(git log -1 --pretty=%s)
    """)
    rc, out, e = exec_cmd(c, cmd, timeout=300)
    if rc != 0:
        err("拉取代码失败")
        show(rc, out, e)
        if "Authentication" in e or "could not read" in e or "403" in e:
            warn("GitHub token 无效或已过期。重新生成一个：")
            dim("https://github.com/settings/tokens  → 勾选 repo")
        elif "Repository not found" in e:
            warn("仓库不存在，或 token 没有该仓库的 repo 权限。")
        sys.exit(7)
    show(rc, out, e)
    ok("代码已拉取，origin 已改回无凭据 URL")


def step_env(c, cfg):
    step(4, TOTAL, "写入 .env（权限 600）")
    body = (
        f"TG_BOT_TOKEN={cfg['tg_token']}\n"
        f"TG_CHAT_ID={cfg['tg_chat']}\n"
        f"SCAN_INTERVAL={cfg['interval']}\n"
        f"SCAN_CONCURRENCY={cfg['concurrency']}\n"
        f"PIC_DIR={cfg['pic_dir']}\n"
        f"TZ={cfg['tz']}\n"
    )
    try:
        sftp = c.open_sftp()
        with sftp.file(f"{DEST}/deploy/.env", "w") as f:
            f.write(body)
        sftp.chmod(f"{DEST}/deploy/.env", 0o600)
        sftp.close()
    except Exception as ex:
        err(f"写 .env 失败：{ex}")
        sys.exit(8)

    rc, out, e = exec_cmd(c, f"ls -l {DEST}/deploy/.env; wc -l < {DEST}/deploy/.env")
    show(rc, out, e)
    ok(".env 已写入（内容不回显）")


def step_dirs(c, cfg):
    step(5, TOTAL, "准备目录")
    rc, out, e = exec_cmd(c, textwrap.dedent(f"""
        mkdir -p {shlex.quote(cfg['pic_dir'])} {DEST}/deploy/state
        chmod 755 {DEST}/deploy/state
        ls -ld {shlex.quote(cfg['pic_dir'])} {DEST}/deploy/state
        echo "PIC_COUNT=$(find {shlex.quote(cfg['pic_dir'])} -maxdepth 3 -type f \\( -iname '*.heic' -o -iname '*.jpg' -o -iname '*.jpeg' -o -iname '*.png' \\) 2>/dev/null | wc -l)"
    """))
    show(rc, out, e)
    if rc != 0:
        err("目录准备失败")
        sys.exit(9)
    ok("目录就绪")


def step_build(c):
    step(6, TOTAL, "构建镜像（首次约 3-8 分钟）")
    say(f"  {C.DIM}构建中，实时输出：{C.END}")
    rc, out, e = exec_cmd(
        c,
        f"cd {DEST}/deploy && docker compose build 2>&1 | tail -40",
        timeout=1800,
        stream=True,
    )
    if rc != 0:
        err("构建失败")
        sys.exit(10)
    ok("镜像构建完成")


def step_up(c):
    step(7, TOTAL, "启动服务")
    rc, out, e = exec_cmd(c, f"cd {DEST}/deploy && docker compose up -d 2>&1 | tail -20")
    show(rc, out, e)
    if rc != 0:
        err("启动失败")
        sys.exit(11)

    time.sleep(3)
    rc, out, e = exec_cmd(
        c, f"cd {DEST}/deploy && docker compose ps")
    show(rc, out, e)

    if "Up" not in out and "running" not in out:
        err("容器没有在运行，查看日志：")
        rc, out, e = exec_cmd(c, f"cd {DEST}/deploy && docker compose logs --tail 50")
        show(rc, out, e)
        sys.exit(12)
    ok("容器已启动")


def step_verify(c):
    step(8, TOTAL, "验证 OCR 后端与日志")
    rc, out, e = exec_cmd(c, textwrap.dedent(f"""
        cd {DEST}/deploy
        docker compose run --rm --entrypoint sh mnemonic-scanner -c '
          echo "--- heif-convert ---"
          heif-convert --version 2>&1 | head -1 || echo MISSING
          echo "--- tesseract ---"
          tesseract --version 2>&1 | head -1 || echo MISSING
          echo "--- scanner ---"
          scanner -h 2>&1 | head -4
        '
    """), timeout=300)
    show(rc, out, e)

    if "MISSING" in out:
        warn("OCR 后端缺失，镜像里的 apt 安装可能失败，检查 Dockerfile")
    else:
        ok("heif-convert / tesseract / scanner 全部可用")

    rc, out, e = exec_cmd(c, f"cd {DEST}/deploy && docker compose logs --tail 25")
    say(f"  {C.DIM}最近日志：{C.END}")
    show(rc, out, e)


# ---------------------------------------------------------------- 主流程

def main():
    p = argparse.ArgumentParser(
        description="部署 mnemonic-scanner 到远程服务器",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=textwrap.dedent("""
            示例：
              python deploy.py
              python deploy.py --host 191.40.4.50 --user root --key ~/.ssh/id_rsa
              TG_BOT_TOKEN=xxx python deploy.py --tg-chat 12345
        """),
    )
    p.add_argument("--host", default=os.environ.get("DEPLOY_HOST", DEFAULT_HOST))
    p.add_argument("--user", default=os.environ.get("DEPLOY_USER", DEFAULT_USER))
    p.add_argument("--port", type=int, default=int(os.environ.get("DEPLOY_PORT", 22)))
    p.add_argument("--password", default=os.environ.get("DEPLOY_PASS", ""))
    p.add_argument("--key", default=os.environ.get("DEPLOY_KEY", ""),
                   help="私钥路径，给了就不用密码")
    p.add_argument("--gh-token", default=os.environ.get("GH_TOKEN", ""),
                   help="GitHub PAT，需要 repo 权限")
    p.add_argument("--tg-token", default=os.environ.get("TG_BOT_TOKEN", ""))
    p.add_argument("--tg-chat", default=os.environ.get("TG_CHAT_ID", ""))
    p.add_argument("--pic-dir", default=os.environ.get("PIC_DIR", DEFAULT_PIC_DIR))
    p.add_argument("--interval", default=os.environ.get("SCAN_INTERVAL", DEFAULT_INTERVAL))
    p.add_argument("--concurrency", default=os.environ.get("SCAN_CONCURRENCY", DEFAULT_CONCURRENCY))
    p.add_argument("--tz", default=os.environ.get("TZ_NAME", "Asia/Singapore"))
    p.add_argument("--yes", action="store_true", help="跳过确认，直接执行")
    args = p.parse_args()

    say(f"{C.B}mnemonic-scanner 部署{C.END}")
    say(f"目标：{args.user}@{args.host}:{args.port}")
    say("")

    # 逐项补齐缺失的参数
    cfg = {
        "host": args.host,
        "user": args.user,
        "port": args.port,
        "password": args.password,
        "key": args.key,
        "gh_token": args.gh_token,
        "tg_token": args.tg_token,
        "tg_chat": args.tg_chat,
        "pic_dir": args.pic_dir,
        "interval": args.interval,
        "concurrency": args.concurrency,
        "tz": args.tz,
    }

    if not cfg["key"] and not cfg["password"]:
        say(f"{C.B}连接方式{C.END}")
        dim("有私钥就填私钥路径，没有就留空走密码")
        key = ask("私钥路径（留空则用密码）", required=False)
        cfg["key"] = key
        if not key:
            cfg["password"] = ask("SSH 密码", secret=True)

    if not cfg["gh_token"]:
        say(f"\n{C.B}GitHub Token{C.END}")
        dim("私有仓库需要。https://github.com/settings/tokens 勾选 repo")
        cfg["gh_token"] = ask("GitHub PAT", secret=True)

    if not cfg["tg_token"]:
        say(f"\n{C.B}Telegram{C.END}")
        dim("找 @BotFather 建 bot 拿 token")
        cfg["tg_token"] = ask("TG_BOT_TOKEN", secret=True)

    if not cfg["tg_chat"]:
        dim("给 bot 发一条消息后访问 getUpdates 拿 chat id")
        cfg["tg_chat"] = ask("TG_CHAT_ID")

    if not cfg["pic_dir"]:
        cfg["pic_dir"] = DEFAULT_PIC_DIR

    # 汇总确认
    say(f"\n{C.B}确认部署参数{C.END}")
    say(f"  服务器    : {cfg['user']}@{cfg['host']}:{cfg['port']}")
    say(f"  认证方式  : {'私钥 ' + cfg['key'] if cfg['key'] else '密码'}")
    say(f"  代码目录  : {DEST}")
    say(f"  图片目录  : {cfg['pic_dir']}")
    say(f"  扫描间隔  : {cfg['interval']}")
    say(f"  并发数    : {cfg['concurrency']}")
    say(f"  Telegram  : chat {cfg['tg_chat']}")
    say(f"  GitHub    : {cfg['gh_token'][:8]}...（已隐藏）")

    if not args.yes and not confirm("\n开始部署？"):
        say("已取消。")
        return 0

    c = None
    try:
        c = preflight(cfg)
        step_docker(c)
        step_source(c, cfg)
        step_env(c, cfg)
        step_dirs(c, cfg)
        step_build(c)
        step_up(c)
        step_verify(c)
    finally:
        if c:
            c.close()

    say(f"\n{C.OK}{'=' * 50}{C.END}")
    say(f"{C.OK}部署完成{C.END}")
    say(f"{C.OK}{'=' * 50}{C.END}")
    say("")
    say(f"  代码    {DEST}")
    say(f"  图片    {cfg['pic_dir']}")
    say("")
    say(f"  {C.B}常用命令{C.END}")
    say(f"    看日志   cd {DEST}/deploy && docker compose logs -f")
    say(f"    重启     cd {DEST}/deploy && docker compose restart")
    say(f"    停止     cd {DEST}/deploy && docker compose down")
    say(f"    更新     cd {DEST} && git pull && cd deploy && docker compose up -d --build")
    say("")
    say(f"  {C.B}首次建议先空跑看识别率（不发 Telegram）{C.END}")
    say(f"    cd {DEST}/deploy && docker compose run --rm mnemonic-scanner \\")
    say(f"      -dir /pics -dry-run -once")
    say("")
    say(f"  {C.WARN}记得去 GitHub 删除刚才用的 token{C.END}")
    say(f"  {C.DIM}https://github.com/settings/tokens{C.END}")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        say("\n中断。")
        sys.exit(130)
