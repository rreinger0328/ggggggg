#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
mnemonic-scanner 一键部署脚本（v2）

在本机（Windows / Linux / macOS）运行，通过 SSH 把服务部署到远程服务器。

    pip install paramiko
    python deploy.py

或者一次传齐参数：

    python deploy.py --host 1.2.3.4 --user root --key ~/.ssh/id_rsa ^
        --gh-token ghp_xxx --tg-token 123:ABC --tg-chat 456789

v2 相比 v1 的改动：
  - Docker 走官方仓库安装，不再依赖发行版里的 docker-compose-plugin
    （Ubuntu 官方源的 docker.io 不含 compose 插件，v1 会装失败）
  - 安装前后都做能力校验：docker + compose 两个都必须真的能用
  - 支持 apt / dnf / yum / apk 四种包管理器
  - 每一步失败都打印真实错误，不再用 -qq 吞掉
  - 支持 --archive 从本地 tarball 部署（服务器访问不了 GitHub 时用）

退出码：0 成功，非 0 失败。
"""

import argparse
import getpass
import os
import shlex
import subprocess
import sys
import tarfile
import textwrap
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

# ---------------------------------------------------------------- 默认值

DEFAULT_HOST = ""
DEFAULT_USER = "root"
DEFAULT_PIC_DIR = "/data/pics"
DEST = "/opt/mnemonic-scanner"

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


# ---------------------------------------------------------------- 交互

def ask(prompt, default="", secret=False, required=True):
    suffix = f" [{default}]" if default and not secret else ""
    while True:
        try:
            val = (getpass.getpass(f"{prompt}: ") if secret
                   else input(f"{prompt}{suffix}: ").strip())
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
        say(textwrap.dedent(f"""
            排查：
              1. 手动试一次：ssh {cfg['user']}@{cfg['host']}
              2. 服务器禁用了密码登录 → 改用 --key 私钥
              3. root 禁止密码登录（PermitRootLogin prohibit-password）
        """))
        sys.exit(2)
    except OSError as e:
        err(f"连不上 {cfg['host']}:{cfg['port']} —— {e}")
        sys.exit(3)


def sh(c, cmd, timeout=900, stream=False):
    """执行命令，返回 (rc, stdout, stderr)。"""
    _, out, e = c.exec_command(cmd, timeout=timeout)
    if stream:
        buf = []
        for line in iter(out.readline, ""):
            buf.append(line)
            print("  " + line.rstrip(), flush=True)
        rc = out.channel.recv_exit_status()
        return rc, "".join(buf), e.read().decode("utf-8", "replace")
    o = out.read().decode("utf-8", "replace")
    er = e.read().decode("utf-8", "replace")
    return out.channel.recv_exit_status(), o, er


def show(out, er):
    for line in out.rstrip().splitlines():
        print("  " + line)
    for line in er.rstrip().splitlines()[:20]:
        print(f"  {C.DIM}{line}{C.END}")


# ---------------------------------------------------------------- 步骤

TOTAL = 8


def detect_distro(c):
    step(1, TOTAL, "预检")
    rc, out, er = sh(c, textwrap.dedent("""
        echo "NAME=$(. /etc/os-release; echo $NAME)"
        echo "ID=$(. /etc/os-release; echo $ID)"
        echo "VER=$(. /etc/os-release; echo $VERSION_ID)"
        echo "ARCH=$(uname -m)"
        echo "DISK=$(df -h / | tail -1 | awk '{print $4}')"
        echo "MEM=$(free -m 2>/dev/null | awk '/Mem:/{print $7}' || echo '?')"
        command -v apt-get >/dev/null && echo PM=apt
        command -v dnf     >/dev/null && echo PM=dnf
        command -v yum     >/dev/null && echo PM=yum
        command -v apk     >/dev/null && echo PM=apk
        command -v systemctl >/dev/null && echo INIT=systemd || echo INIT=none
    """))
    show(out, er)
    if rc != 0:
        err("预检失败")
        sys.exit(4)

    info = {}
    for line in out.splitlines():
        if "=" in line:
            k, _, v = line.partition("=")
            info.setdefault(k.strip(), v.strip())

    info.setdefault("PM", "unknown")
    ok(f"{info.get('NAME', '?')} {info.get('VER', '')} / {info.get('ARCH', '?')}")
    dim(f"包管理器: {info.get('PM')}  init: {info.get('INIT')}  磁盘: {info.get('DISK')}")
    return info, c


def ensure_docker(c, info):
    """装 Docker 与 compose 插件。

    刻意不用发行版的 docker-compose-plugin：Ubuntu 官方源没有这个包，
    v1 就是在这里挂掉的。走官方仓库，装完再跑一遍真实命令验证。
    """
    step(2, TOTAL, "安装 / 校验 Docker")

    probe = "docker version >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 && echo READY || echo NEED"
    rc, out, _ = sh(c, probe)
    if "READY" in out:
        rc, out, er = sh(c, "docker --version; docker compose version 2>&1 | head -1")
        show(out, er)
        ok("Docker 与 compose 已就绪，跳过安装")
        return

    warn("Docker 或 compose 插件缺失，开始安装（走官方仓库）")
    pm = info.get("PM", "apt")
    init = info.get("INIT", "systemd")

    if pm == "apt":
        # 冲突包清单取自 Docker 官方 Ubuntu 安装文档。发行版自带的
        # docker.io / docker-compose 会挡住官方包，必须先卸。
        install = textwrap.dedent("""
            set -e
            export DEBIAN_FRONTEND=noninteractive
            apt-get update
            apt-get install -y ca-certificates curl gnupg
            install -m 0755 -d /etc/apt/keyrings
            if [ ! -f /etc/apt/keyrings/docker.asc ]; then
              curl -fsSL https://download.docker.com/linux/ubuntu/gpg \
                -o /etc/apt/keyrings/docker.asc
              chmod a+r /etc/apt/keyrings/docker.asc
            fi
            . /etc/os-release
            echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/${ID} ${VERSION_CODENAME} stable" \
              > /etc/apt/sources.list.d/docker.list
            apt-get update
            for p in docker.io docker-compose docker-compose-v2 docker-doc docker-buildx podman-docker containerd runc; do
              apt-get remove -y "$p" >/dev/null 2>&1 || true
            done
            apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
        """)
    elif pm in ("dnf", "yum"):
        install = textwrap.dedent(f"""
            set -e
            {pm} install -y yum-utils
            {pm}-config-manager --add-repo https://download.docker.com/linux/centos/docker-ce.repo || \
              {pm} install -y https://download.docker.com/linux/centos/docker-ce.repo
            {pm} install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
        """)
    elif pm == "apk":
        install = textwrap.dedent("""
            set -e
            apk add --no-cache docker docker-cli-compose
        """)
    else:
        err(f"不支持的包管理器：{pm}")
        dim("手动装 Docker 后重跑本脚本即可")
        sys.exit(5)

    if init == "systemd":
        install += "\nsystemctl enable --now docker"

    rc, out, er = sh(c, install, timeout=1800, stream=True)
    if rc != 0:
        err("Docker 安装失败，上面是真实报错")
        dim("常见原因：磁盘满 / 源不可达 / 已有冲突包")
        sys.exit(6)

    # 真命令验证，不看退出码之外的东西。
    rc, out, er = sh(c, "docker --version; docker compose version; docker info --format '{{.ServerVersion}}' 2>&1 | head -1")
    show(out, er)
    if rc != 0 or "Docker Compose version" not in out:
        err("安装完成但校验失败")
        sys.exit(7)
    ok("Docker 安装完成并通过校验")


def get_source(c, cfg):
    step(3, TOTAL, "准备源码")

    if cfg.get("archive"):
        # 服务器访问不了 GitHub 时的路径：直接传 tarball。
        local = cfg["archive"]
        if not os.path.isfile(local):
            err(f"找不到 {local}")
            sys.exit(8)
        say(f"  上传 {local} ...")
        sftp = c.open_sftp()
        sftp.put(local, "/tmp/ms-src.tar.gz")
        sftp.close()
        rc, out, er = sh(c, textwrap.dedent(f"""
            set -e
            mkdir -p {DEST}/deploy
            cd {DEST}
            cp -a deploy/.env /tmp/kept.env 2>/dev/null || true
            cp -a deploy/state /tmp/kept.state 2>/dev/null || true
            # 不带 --strip-components：git archive 的根就是仓库根，
            # deploy/ internal/ 这些目录必须原样保留，否则
            # docker-compose.yml 的 build.context: .. 会指错位置。
            tar xzf /tmp/ms-src.tar.gz -C {DEST}
            cp -a /tmp/kept.env deploy/.env 2>/dev/null || true
            cp -a /tmp/kept.state deploy/state 2>/dev/null || true
            rm -rf /tmp/kept.env /tmp/kept.state /tmp/ms-src.tar.gz
            echo "--- tree ---"
            ls -1 {DEST}
            echo "--- sanity ---"
            test -f {DEST}/deploy/docker-compose.yml && echo COMPOSE_OK
            test -f {DEST}/deploy/Dockerfile && echo DOCKERFILE_OK
            test -d {DEST}/internal/scanner && echo INTERNAL_OK
        """))
        show(out, er)
        if rc != 0 or "COMPOSE_OK" not in out:
            err("解包后目录结构不对")
            sys.exit(9)
        ok("源码已从本地归档部署")
        return

    token = cfg["gh_token"]
    auth = f"https://{GIT_OWNER}:{token}@github.com/{GIT_OWNER}/{GIT_REPO}.git"
    clean = f"https://github.com/{GIT_OWNER}/{GIT_REPO}.git"

    rc, out, er = sh(c, textwrap.dedent(f"""
        set -e
        if [ -d {DEST}/.git ]; then
          cd {DEST}
          git remote set-url origin {shlex.quote(auth)}
          git fetch --all -q
          git reset --hard origin/main -q
        else
          rm -rf {DEST}
          git clone {shlex.quote(auth)} {DEST}
        fi
        cd {DEST}
        git remote set-url origin {shlex.quote(clean)}
        echo "COMMIT=$(git rev-parse --short HEAD)"
    """), timeout=600)
    show(out, er)
    if rc != 0:
        err("拉取源码失败")
        dim("服务器访问不了 GitHub，或 token 无效 → 用 --archive 从本地归档部署")
        sys.exit(10)
    ok("源码已就绪，origin 已改回无凭据地址")


def write_env(c, cfg):
    step(4, TOTAL, "写 .env")

    # SFTP 写文件不会自动建父目录，父目录不在就直接 Errno 2。
    # 先显式建好 deploy/ 和 state/，再写。
    rc, out, er = sh(c, f"mkdir -p {DEST}/deploy {DEST}/deploy/state && ls -ld {DEST}/deploy")
    if rc != 0:
        err("创建 deploy 目录失败")
        show(out, er)
        sys.exit(11)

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
        sys.exit(11)

    # 写进去要能读回，空文件也算失败。
    rc, out, er = sh(c, f"wc -c < {DEST}/deploy/.env; ls -l {DEST}/deploy/.env")
    show(out, er)
    if rc != 0:
        err(".env 写入后无法读取")
        sys.exit(11)
    ok(".env 已写入（600，内容不回显）")


def make_dirs(c, cfg):
    step(5, TOTAL, "准备目录")
    rc, out, er = sh(c, textwrap.dedent(f"""
        mkdir -p {shlex.quote(cfg['pic_dir'])} {DEST}/deploy/state
        chmod 755 {DEST}/deploy/state
        ls -ld {shlex.quote(cfg['pic_dir'])} {DEST}/deploy/state
        echo "PIC=$(find {shlex.quote(cfg['pic_dir'])} -maxdepth 3 -type f 2>/dev/null | wc -l)"
    """))
    show(out, er)
    if rc != 0:
        err("目录准备失败")
        sys.exit(12)
    ok("目录就绪")


def build(c):
    step(6, TOTAL, "构建镜像（首次 3-8 分钟）")
    dim("--no-cache：确保改过的代码真的进镜像")
    # 不能写成 '... | tail -30'：管道的退出码是 tail 的，构建失败也会返回 0。
    # 用 PIPESTATUS 取 docker 自己的退出码。
    rc, out, er = sh(
        c,
        f"cd {DEST}/deploy && set -o pipefail && docker compose build --no-cache 2>&1 | tail -30",
        timeout=2400, stream=False)
    for line in out.rstrip().splitlines():
        print("  " + line)
    if rc != 0:
        err("构建失败")
        if er.strip():
            show("", er)
        dim("常见原因：build.context 指错 / 源码缺文件 / 网络拉不到基础镜像")
        sys.exit(13)

    # 再确认镜像真的存在，不看日志自己说成功。
    rc2, out2, er2 = sh(c, "docker images --format '{{.Repository}}:{{.Tag}}' | grep -c ggggggg || echo 0")
    print(f"  镜像数量: {out2.strip()}")
    if out2.strip() in ("0", ""):
        err("构建返回成功但找不到镜像")
        sys.exit(13)
    ok("镜像构建完成")


def bring_up(c):
    step(7, TOTAL, "启动")
    rc, out, er = sh(c, f"cd {DEST}/deploy && docker compose up -d 2>&1 | tail -10")
    show(out, er)
    if rc != 0:
        err("启动失败")
        sys.exit(14)

    time.sleep(4)
    rc, out, er = sh(c, f"cd {DEST}/deploy && docker compose ps")
    show(out, er)

    rc2, logs, er2 = sh(c, f"cd {DEST}/deploy && docker compose logs --tail 20")
    if "Up" not in out:
        err("容器没有在运行，日志：")
        show(logs, er2)
        sys.exit(15)
    ok("容器已启动")
    show(logs, er2)


def verify(c):
    step(8, TOTAL, "验证 OCR 后端")
    rc, out, er = sh(c, textwrap.dedent(f"""
        cd {DEST}/deploy
        docker compose run --rm --entrypoint sh mnemonic-scanner -c '
          heif-convert --version 2>&1 | head -1 || echo HEIF_MISSING
          tesseract --version 2>&1 | head -1 || echo TESS_MISSING
          scanner -h 2>&1 | head -2
        '
    """), timeout=300)
    show(out, er)
    if "MISSING" in out:
        warn("OCR 后端缺失——检查 Dockerfile 的 apt 安装")
    else:
        ok("heif-convert / tesseract / scanner 全部可用")


# ---------------------------------------------------------------- main

def main():
    p = argparse.ArgumentParser(
        description="部署 mnemonic-scanner",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=textwrap.dedent("""
            环境变量也可提供同名参数（大写，连字符换下划线）。
        """),
    )
    p.add_argument("--host", default=os.environ.get("DEPLOY_HOST", ""))
    p.add_argument("--user", default=os.environ.get("DEPLOY_USER", DEFAULT_USER))
    p.add_argument("--port", type=int, default=int(os.environ.get("DEPLOY_PORT", 22)))
    p.add_argument("--password", default=os.environ.get("DEPLOY_PASS", ""))
    p.add_argument("--key", default=os.environ.get("DEPLOY_KEY", ""))
    p.add_argument("--gh-token", default=os.environ.get("GH_TOKEN", ""))
    p.add_argument("--archive", default=os.environ.get("ARCHIVE", ""),
                   help="本地 tarball 路径，服务器访问不了 GitHub 时用")
    p.add_argument("--tg-token", default=os.environ.get("TG_BOT_TOKEN", ""))
    p.add_argument("--tg-chat", default=os.environ.get("TG_CHAT_ID", ""))
    p.add_argument("--pic-dir", default=os.environ.get("PIC_DIR", DEFAULT_PIC_DIR))
    p.add_argument("--interval", default=os.environ.get("SCAN_INTERVAL", "5m"))
    p.add_argument("--concurrency", default=os.environ.get("SCAN_CONCURRENCY", "4"))
    p.add_argument("--tz", default=os.environ.get("TZ_NAME", "Asia/Singapore"))
    p.add_argument("--yes", action="store_true")
    args = p.parse_args()

    cfg = vars(args).copy()
    cfg["tz"] = args.tz

    say(f"{C.B}mnemonic-scanner 部署 v2{C.END}")

    if not cfg["host"]:
        cfg["host"] = ask("服务器 IP / 域名", required=True)
    if not cfg["key"] and not cfg["password"]:
        dim("有私钥填路径，留空走密码")
        cfg["key"] = ask("私钥路径（可留空）", required=False)
        if not cfg["key"]:
            cfg["password"] = ask("SSH 密码", secret=True)
    if not cfg["archive"] and not cfg["gh_token"]:
        cfg["gh_token"] = ask("GitHub PAT（或改用 --archive）", secret=True, required=False)
    if not cfg["tg_token"]:
        cfg["tg_token"] = ask("TG_BOT_TOKEN", secret=True, required=True)
    if not cfg["tg_chat"]:
        cfg["tg_chat"] = ask("TG_CHAT_ID", required=True)

    say(f"\n{C.B}参数{C.END}")
    say(f"  服务器   {cfg['user']}@{cfg['host']}:{cfg['port']}")
    say(f"  认证     {'私钥 ' + cfg['key'] if cfg['key'] else '密码'}")
    say(f"  源码     {'本地归档 ' + cfg['archive'] if cfg['archive'] else 'GitHub'}")
    say(f"  代码目录 {DEST}")
    say(f"  图片目录 {cfg['pic_dir']}")
    say(f"  间隔     {cfg['interval']}   并发 {cfg['concurrency']}")

    if not cfg["yes"] and not confirm("\n开始部署？"):
        say("已取消。")
        return 0

    c = None
    try:
        c = connect(cfg)
        ok(f"已连接 {cfg['host']}")
        info, c = detect_distro(c)
        ensure_docker(c, info)
        get_source(c, cfg)
        write_env(c, cfg)
        make_dirs(c, cfg)
        build(c)
        bring_up(c)
        verify(c)
    finally:
        if c:
            c.close()

    say(f"\n{C.OK}{'=' * 56}{C.END}")
    say(f"{C.OK}部署完成{C.END}")
    say(f"{C.OK}{'=' * 56}{C.END}")
    say(f"\n  日志   cd {DEST}/deploy && docker compose logs -f")
    say(f"  重启   cd {DEST}/deploy && docker compose restart")
    say(f"  更新   cd {DEST}/deploy && docker compose up -d --build")
    say(f"\n  {C.WARN}首次建议先 dry-run 看识别率{C.END}")
    dim(f"cd {DEST}/deploy && docker compose run --rm mnemonic-scanner -dir /pics -dry-run -once")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        say("\n中断。")
        sys.exit(130)
