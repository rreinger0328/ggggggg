#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
mnemonic-scanner 一键部署（v3）

本机运行，通过 SSH 把服务部署到远程服务器。所有密钥运行时输入，不入库。

    pip install paramiko
    python deploy3.py

带参数运行：

    python deploy3.py ^
      --host 1.2.3.4 --user root --key D:\\test ^
      --tg-token 123456:AAH... --tg-chat 8610683226

自动识别 CPU 数并按 vCPU-1 设置并发，按内存的 40% 设置容器上限。

退出码：0 成功，非 0 失败。
"""

import argparse
import getpass
import os
import shlex
import sys
import time

try:
    import paramiko
except ImportError:
    sys.exit("缺少 paramiko，请先执行：pip install paramiko")

if sys.platform == "win32":
    try:
        sys.stdout.reconfigure(encoding="utf-8", errors="replace")
        sys.stderr.reconfigure(encoding="utf-8", errors="replace")
    except (AttributeError, OSError):
        pass

DEST = "/opt/mnemonic-scanner"
PIC_DIR = "/data/pics"
ARCHIVE_DIR = "/data/archive"

GIT_OWNER = "rreinger0328"
GIT_REPO = "ggggggg"


class C:
    OK = "\033[92m"
    WARN = "\033[93m"
    ERR = "\033[91m"
    DIM = "\033[2m"
    B = "\033[1m"
    END = "\033[0m"


def say(m=""):
    print(m, flush=True)


def step(n, total, m):
    say(f"\n{C.B}[{n}/{total}]{C.END} {m}")


def ok(m):
    say(f"  {C.OK}✓{C.END} {m}")


def warn(m):
    say(f"  {C.WARN}!{C.END} {m}")


def err(m):
    say(f"  {C.ERR}✗{C.END} {m}")


def dim(m):
    say(f"  {C.DIM}{m}{C.END}")


def ask(prompt, default="", secret=False, required=True):
    suffix = f" [{default}]" if default and not secret else ""
    while True:
        try:
            v = (getpass.getpass(f"{prompt}: ") if secret
                 else input(f"{prompt}{suffix}: ").strip())
        except (EOFError, KeyboardInterrupt):
            say("\n已取消。")
            sys.exit(1)
        if not v and default:
            v = default
        if v or not required:
            return v
        say("  该值必填。")


def confirm(prompt, default=True):
    hint = "Y/n" if default else "y/N"
    try:
        v = input(f"{prompt} [{hint}]: ").strip().lower()
    except (EOFError, KeyboardInterrupt):
        return default
    return default if not v else v in ("y", "yes", "是", "1")


# ---------------------------------------------------------------- SSH


def connect(cfg):
    c = paramiko.SSHClient()
    c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
    kw = dict(hostname=cfg["host"], username=cfg["user"], port=cfg["port"],
              timeout=25, banner_timeout=30, auth_timeout=30,
              look_for_keys=False, allow_agent=False)
    if cfg.get("key"):
        kw["key_filename"] = cfg["key"]
    else:
        kw["password"] = cfg["password"]
    try:
        c.connect(**kw)
        return c
    except paramiko.AuthenticationException:
        err(f"认证失败：{cfg['user']}@{cfg['host']}")
        say(f"  先手动试一次：ssh {cfg['user']}@{cfg['host']}")
        say("  进不去多半是服务器禁用了密码登录，改用 --key 私钥")
        sys.exit(2)
    except OSError as e:
        err(f"连不上 {cfg['host']}:{cfg['port']} —— {e}")
        sys.exit(3)


def sh(c, cmd, timeout=1800, stream=False):
    _, out, e = c.exec_command(cmd, timeout=timeout)
    if stream:
        buf = []
        for line in iter(out.readline, ""):
            buf.append(line)
            print("  " + line.rstrip(), flush=True)
        return out.channel.recv_exit_status(), "".join(buf), e.read().decode("utf-8", "replace")
    o = out.read().decode("utf-8", "replace")
    er = e.read().decode("utf-8", "replace")
    return out.channel.recv_exit_status(), o, er


def show(out, er):
    for line in out.rstrip().splitlines():
        print("  " + line)
    for line in er.rstrip().splitlines()[:15]:
        print(f"  {C.DIM}{line}{C.END}")


# ---------------------------------------------------------------- steps

TOTAL = 8


def step_probe(c):
    step(1, TOTAL, "预检")
    rc, out, er = sh(c, """
        . /etc/os-release 2>/dev/null && echo "OS=$PRETTY_NAME"
        echo "CPUS=$(nproc)"
        echo "MEM_MB=$(free -m | awk '/Mem:/{print $2}')"
        echo "DISK=$(df -h / | tail -1 | awk '{print $4}')"
        command -v apt-get >/dev/null && echo PM=apt
        command -v dnf >/dev/null && echo PM=dnf
        command -v yum >/dev/null && echo PM=yum
        command -v docker >/dev/null && echo HAVE_DOCKER=1 || echo HAVE_DOCKER=0
        docker compose version >/dev/null 2>&1 && echo HAVE_COMPOSE=1 || echo HAVE_COMPOSE=0
    """)
    show(out, er)
    if rc != 0:
        err("预检失败")
        sys.exit(4)

    info = {}
    for line in out.splitlines():
        if "=" in line:
            k, _, v = line.partition("=")
            info[k.strip()] = v.strip()

    cpus = int(info.get("CPUS", "2") or 2)
    mem = int(info.get("MEM_MB", "4096") or 4096)

    # Concurrency = vCPU - 1: tesseract is CPU-bound, extra workers only cause
    # every call to hit its timeout.
    info["concurrency"] = str(max(1, cpus - 1))
    # Container gets 40% of host memory but never less than 2 GB, and the tmpfs
    # cap must leave room for crop rendering.
    mem_gb = max(2, int(mem * 0.4 / 1024))
    info["mem_limit"] = f"{mem_gb}g"
    info["tmpfs"] = f"{'512m' if mem_gb < 4 else '2g'}"
    info["cpu_limit"] = f"{max(1.0, cpus - 1.0):.1f}"

    ok(f"{info.get('OS', '?')} · {cpus} 核 · {mem} MB · 磁盘 {info.get('DISK', '?')}")
    dim(f"并发 {info['concurrency']} · mem {info['mem_limit']} · "
        f"cpu {info['cpu_limit']} · tmpfs {info['tmpfs']}")
    return info


def step_docker(c, info):
    step(2, TOTAL, "Docker")
    if info.get("HAVE_DOCKER") == "1" and info.get("HAVE_COMPOSE") == "1":
        rc, out, er = sh(c, "docker --version; docker compose version")
        show(out, er)
        ok("已安装，跳过")
        return

    warn("缺失，从官方仓库安装")
    pm = next((p for p in ("apt", "dnf", "yum") if info.get(p) == p), "")
    if pm == "apt":
        script = """
            set -e
            export DEBIAN_FRONTEND=noninteractive
            apt-get update
            apt-get install -y ca-certificates curl gnupg
            install -m 0755 -d /etc/apt/keyrings
            curl -fsSL https://download.docker.com/linux/ubuntu/gpg \
              -o /etc/apt/keyrings/docker.asc
            chmod a+r /etc/apt/keyrings/docker.asc
            . /etc/os-release
            echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/${ID} ${VERSION_CODENAME} stable" \
              > /etc/apt/sources.list.d/docker.list
            apt-get update
            for p in docker.io docker-compose docker-compose-v2 docker-doc docker-buildx podman-docker containerd runc; do
              apt-get remove -y "$p" >/dev/null 2>&1 || true
            done
            apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
            systemctl enable --now docker
        """
    elif pm in ("dnf", "yum"):
        script = f"""
            set -e
            {pm} install -y yum-utils
            {pm}-config-manager --add-repo https://download.docker.com/linux/centos/docker-ce.repo || true
            {pm} install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
            systemctl enable --now docker
        """
    else:
        err("不支持的系统，请手动装 Docker 后重跑")
        sys.exit(5)

    rc, out, er = sh(c, script, timeout=1800, stream=True)
    if rc != 0:
        err("Docker 安装失败，上面是真实报错")
        sys.exit(6)

    rc, out, er = sh(c, "docker --version; docker compose version")
    show(out, er)
    if "Docker Compose version" not in out:
        err("安装完成但 compose 不可用")
        sys.exit(7)
    ok("安装完成")


def step_source(c, cfg):
    step(3, TOTAL, "源码")

    if cfg.get("archive"):
        local = cfg["archive"]
        if not os.path.isfile(local):
            err(f"找不到 {local}")
            dim("先用 git archive 打包：git archive --format=tar.gz -o src.tar.gz HEAD")
            sys.exit(8)
        say(f"  上传 {os.path.basename(local)} ({os.path.getsize(local)//1024} KB) ...")
        sftp = c.open_sftp()
        sftp.put(local, "/tmp/ms-src.tar.gz")
        sftp.close()

        rc, out, er = sh(c, f"""
            set -e
            mkdir -p {DEST}
            cd {DEST}
            cp -a deploy/.env /tmp/keep.env 2>/dev/null || true
            cp -a deploy/state /tmp/keep.state 2>/dev/null || true
            tar xzf /tmp/ms-src.tar.gz -C {DEST}
            cp -a /tmp/keep.env deploy/.env 2>/dev/null || true
            cp -a /tmp/keep.state deploy/state 2>/dev/null || true
            rm -rf /tmp/keep.env /tmp/keep.state /tmp/ms-src.tar.gz
            test -f deploy/docker-compose.yml && echo COMPOSE_OK
        """)
        show(out, er)
        if rc != 0 or "COMPOSE_OK" not in out:
            err("解包后结构不对")
            sys.exit(9)
        ok("源码已部署")
        return

    token = cfg["gh_token"]
    auth = f"https://{GIT_OWNER}:{token}@github.com/{GIT_OWNER}/{GIT_REPO}.git"
    clean = f"https://github.com/{GIT_OWNER}/{GIT_REPO}.git"

    rc, out, er = sh(c, f"""
        set -e
        if [ -d {DEST}/.git ]; then
          cd {DEST}
          git remote set-url origin {shlex.quote(auth)}
          git fetch --all -q && git reset --hard origin/main -q
        else
          rm -rf {DEST}
          git clone {shlex.quote(auth)} {DEST}
        fi
        cd {DEST}
        git remote set-url origin {shlex.quote(clean)}
        git rev-parse --short HEAD
    """, timeout=600)
    show(out, er)
    if rc != 0:
        err("拉取失败")
        dim("服务器访问不了 GitHub 就用 --archive 从本地传")
        sys.exit(10)
    ok("源码已就绪")


def step_env(c, cfg, info):
    step(4, TOTAL, "配置 .env")

    rc, _, _ = sh(c, f"mkdir -p {DEST}/deploy {DEST}/deploy/state")
    if rc != 0:
        err("建目录失败")
        sys.exit(11)

    body = f"""TG_BOT_TOKEN={cfg['tg_token']}
TG_CHAT_ID={cfg['tg_chat']}
SCAN_INTERVAL={cfg['interval']}
SCAN_CONCURRENCY={info['concurrency']}
STATE_PATH=/state/state.json
PIC_DIR={PIC_DIR}
ARCHIVE_HOST_DIR={ARCHIVE_DIR}
ARCHIVE_ON=true
RETAIN_DAYS={cfg['retain_days']}
PRUNE_EVERY=1h
DIGEST_SIZE={cfg['digest_size']}
DIGEST_INTERVAL={cfg['digest_interval']}
DIGEST_PHOTOS={cfg['digest_photos']}
TZ={cfg['tz']}
MEM_LIMIT={info['mem_limit']}
CPU_LIMIT={info['cpu_limit']}
"""
    try:
        sftp = c.open_sftp()
        with sftp.file(f"{DEST}/deploy/.env", "w") as f:
            f.write(body)
        sftp.chmod(f"{DEST}/deploy/.env", 0o600)
        sftp.close()
    except Exception as ex:
        err(f"写 .env 失败：{ex}")
        sys.exit(11)

    ok(".env 已写入（600，不回显）")


def step_dirs(c):
    step(5, TOTAL, "目录")
    rc, out, er = sh(c, f"""
        mkdir -p {PIC_DIR} {ARCHIVE_DIR} {DEST}/deploy/state
        grep -q ' {DEST}/deploy/state ' /proc/mounts 2>/dev/null || true
        ls -ld {PIC_DIR} {ARCHIVE_DIR}
        echo "PIC_FILES=$(find {PIC_DIR} -type f 2>/dev/null | wc -l)"
    """)
    show(out, er)
    if rc != 0:
        err("目录准备失败")
        sys.exit(12)
    ok("目录就绪")


def step_build(c):
    step(6, TOTAL, "构建镜像（首次 3-8 分钟）")
    dim("--no-cache：确保代码改动进镜像")
    rc, out, er = sh(c, f"cd {DEST}/deploy && set -o pipefail && docker compose build --no-cache 2>&1 | tail -12")
    for line in out.rstrip().splitlines():
        print("  " + line)
    if rc != 0:
        err("构建失败")
        if er.strip():
            show("", er)
        sys.exit(13)

    rc, out, _ = sh(c, "docker images --format '{{.Repository}}' | grep -c ggggggg || echo 0")
    if out.strip() in ("0", ""):
        err("构建返回成功但找不到镜像")
        sys.exit(13)
    ok("镜像构建完成")


def step_up(c):
    step(7, TOTAL, "启动")
    rc, out, er = sh(c, f"cd {DEST}/deploy && docker compose up -d 2>&1 | tail -8")
    show(out, er)
    if rc != 0:
        err("启动失败")
        sys.exit(14)

    time.sleep(5)
    rc, out, er = sh(c, f"cd {DEST}/deploy && docker compose ps")
    show(out, er)
    if "Up" not in out:
        err("容器未运行，日志：")
        rc2, logs, er2 = sh(c, f"cd {DEST}/deploy && docker compose logs --tail 25")
        show(logs, er2)
        sys.exit(15)
    ok("容器已启动")


def step_verify(c):
    step(8, TOTAL, "验证")
    rc, out, er = sh(c, f"""
        cd {DEST}/deploy
        docker compose run --rm --entrypoint sh mnemonic-scanner -c '
          command -v heif-convert && heif-convert 2>&1 | head -1
          tesseract --version 2>&1 | head -1
          scanner -h 2>&1 | head -2
        '
    """, timeout=300)
    show(out, er)
    if "heif-convert" not in out or "tesseract" not in out:
        warn("OCR 后端可能缺失，检查 Dockerfile")
    else:
        ok("OCR 后端可用")

    rc, out, er = sh(c, f"cd {DEST}/deploy && docker compose logs --tail 12")
    say(f"  {C.DIM}启动日志：{C.END}")
    show(out, er)


# ---------------------------------------------------------------- main


def main():
    p = argparse.ArgumentParser(description="部署 mnemonic-scanner")
    p.add_argument("--host", default=os.environ.get("DEPLOY_HOST", ""))
    p.add_argument("--user", default=os.environ.get("DEPLOY_USER", "root"))
    p.add_argument("--port", type=int, default=int(os.environ.get("DEPLOY_PORT", 22)))
    p.add_argument("--password", default=os.environ.get("DEPLOY_PASS", ""))
    p.add_argument("--key", default=os.environ.get("DEPLOY_KEY", ""))
    p.add_argument("--gh-token", default=os.environ.get("GH_TOKEN", ""))
    p.add_argument("--archive", default=os.environ.get("ARCHIVE", ""),
                   help="本地 tarball，服务器上不了 GitHub 时用")
    p.add_argument("--tg-token", default=os.environ.get("TG_BOT_TOKEN", ""))
    p.add_argument("--tg-chat", default=os.environ.get("TG_CHAT_ID", ""))
    p.add_argument("--interval", default="5m")
    p.add_argument("--retain-days", default="2")
    p.add_argument("--digest-size", default="20")
    p.add_argument("--digest-interval", default="10m")
    p.add_argument("--digest-photos", default="true")
    p.add_argument("--tz", default="Asia/Singapore")
    p.add_argument("--yes", action="store_true")
    args = p.parse_args()

    cfg = vars(args).copy()
    say(f"{C.B}mnemonic-scanner 部署 v3{C.END}")

    if not cfg["host"]:
        cfg["host"] = ask("服务器 IP", required=True)
    if not cfg["key"] and not cfg["password"]:
        dim("有私钥填路径，留空走密码")
        cfg["key"] = ask("私钥路径（可留空）", required=False)
        if not cfg["key"]:
            cfg["password"] = ask("SSH 密码", secret=True)
    if not cfg["archive"] and not cfg["gh_token"]:
        cfg["gh_token"] = ask("GitHub token（或改用 --archive）", secret=True, required=False)
    if not cfg["tg_token"]:
        dim("格式：数字:字母数字，共约 46 字符")
        cfg["tg_token"] = ask("TG_BOT_TOKEN", secret=True, required=True)
    if not cfg["tg_chat"]:
        cfg["tg_chat"] = ask("TG_CHAT_ID", required=True)

    say(f"\n{C.B}参数{C.END}")
    say(f"  服务器 {cfg['user']}@{cfg['host']}:{cfg['port']}")
    say(f"  认证   {'私钥' if cfg['key'] else '密码'}")
    say(f"  源码   {'本地归档' if cfg['archive'] else 'GitHub'}")
    say(f"  图片   {PIC_DIR}   归档 {ARCHIVE_DIR}（保留 {cfg['retain_days']} 天）")

    if not cfg["yes"] and not confirm("\n开始部署？"):
        say("已取消。")
        return 0

    c = None
    try:
        c = connect(cfg)
        ok(f"已连接 {cfg['host']}")
        info = step_probe(c)
        step_docker(c, info)
        step_source(c, cfg)
        step_env(c, cfg, info)
        step_dirs(c)
        step_build(c)
        step_up(c)
        step_verify(c)
    finally:
        if c:
            c.close()

    say(f"\n{C.OK}{'=' * 54}{C.END}")
    say(f"{C.OK}部署完成{C.END}")
    say(f"{C.OK}{'=' * 54}{C.END}")
    say(f"\n  日志   cd {DEST}/deploy && docker compose logs -f")
    say(f"  重启   cd {DEST}/deploy && docker compose restart")
    say(f"  更新   cd {DEST}/deploy && docker compose up -d --build")
    say(f"  停止   cd {DEST}/deploy && docker compose down")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        say("\n中断。")
        sys.exit(130)
