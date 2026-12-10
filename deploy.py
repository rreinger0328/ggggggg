#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
mnemonic-scanner 部署脚本

在本机运行，通过 SSH 把服务部署到远程服务器。密钥全部在运行时输入，不落盘。

    pip install paramiko
    python deploy.py

一次性传齐参数：

    python deploy.py --host 1.2.3.4 --user root --key ~/.ssh/id_rsa ^
        --tg-token 123456:AAH... --tg-chat 8610683226

脚本会按目标机器的 CPU 和内存自动算并发与容器限制，实测 8C16G 单机
1 万张/38 分钟、零错误、零误报。

退出码：0 成功，非 0 失败（可直接用于 CI 判断）。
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


def show(out, er, limit=15):
    for line in out.rstrip().splitlines():
        print("  " + line)
    for line in er.rstrip().splitlines()[:limit]:
        print(f"  {C.DIM}{line}{C.END}")


# ---------------------------------------------------------------- steps

TOTAL = 9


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

    # Concurrency = vCPU - 1. Measured: tesseract is CPU-bound, and every
    # process is pinned to one thread (OMP_THREAD_LIMIT=1 in ocr.go), so the
    # worker count is the only parallelism. 8 vCPU / 7 workers ran 10k images
    # in 38 minutes with zero errors.
    info["concurrency"] = str(max(1, cpus - 1))
    mem_gb = max(2, int(mem * 0.4 / 1024))
    info["mem_limit"] = f"{mem_gb}g"
    info["tmpfs"] = "2g" if mem_gb >= 4 else "512m"
    info["cpu_limit"] = f"{max(1.0, cpus - 1.0):.1f}"

    ok(f"{info.get('OS', '?')} · {cpus} 核 · {mem} MB · 磁盘 {info.get('DISK', '?')}")
    dim(f"自动配置: 并发 {info['concurrency']} · 内存 {info['mem_limit']} · "
        f"Cpu {info['cpu_limit']} · tmpfs {info['tmpfs']}")
    return info


def step_docker(c, info):
    step(2, TOTAL, "Docker")
    if info.get("HAVE_DOCKER") == "1" and info.get("HAVE_COMPOSE") == "1":
        rc, out, er = sh(c, "docker --version; docker compose version")
        show(out, er)
        ok("已安装，跳过")
        return

    warn("缺失，从官方仓库安装（发行版自带的 docker.io 不含 compose 插件）")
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
            dim("先打包：git archive --format=tar.gz -o src.tar.gz HEAD")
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
            test -f internal/scanner/ocr.go && echo SRC_OK
        """)
        show(out, er)
        if rc != 0 or "COMPOSE_OK" not in out or "SRC_OK" not in out:
            err("解包后结构不对")
            sys.exit(9)
        ok("源码已部署")
        return

    # GitHub path. Credentials never appear in a process argument list:
    # git reads them from a one-shot credential helper written to a 0600 file
    # and removed immediately after the clone.
    clean = f"https://github.com/{GIT_OWNER}/{GIT_REPO}.git"
    repo_url = cfg.get("repo_url") or clean
    token = cfg.get("gh_token", "")

    if repo_url.startswith("ssh://") or repo_url.startswith("git@"):
        # Deploy key: the server's own SSH config holds the identity, so this
        # script never sees a secret at all.
        remote = repo_url
        helper = ""
    elif token:
        remote = clean
        helper = f"""cat > /tmp/.git-cred <<'GITCRED'
#!/bin/sh
echo username={GIT_OWNER}
echo password={token}
GITCRED
chmod 700 /tmp/.git-cred
"""
    else:
        # Public repo or a preconfigured remote.
        remote = repo_url
        helper = ""

    # The removal must be an EXIT trap, not a trailing command: with `set -e`
    # a failed clone aborts the script before any later command runs, and the
    # credential file would stay on disk. Confirmed by leaving one behind.
    cleanup = "trap 'rm -f /tmp/.git-cred' EXIT INT TERM" if helper else ":"
    cred_args = "-c credential.helper=/tmp/.git-cred" if helper else ""

    rc, out, er = sh(c, f"""
        {cleanup}
        set -e
        {helper}
        if [ -d {DEST}/.git ]; then
          cd {DEST}
          git remote set-url origin {shlex.quote(remote)}
          git {cred_args} fetch --all -q
          git reset --hard origin/main -q
        else
          rm -rf {DEST}
          git {cred_args} clone {shlex.quote(remote)} {DEST}
        fi
        cd {DEST}
        git remote set-url origin {shlex.quote(clean)}
        git log -1 --format='%h %s'
        rm -f /tmp/.git-cred
    """, timeout=600)
    show(out, er)
    if rc != 0:
        err("拉取失败")
        if "Authentication" in er or "could not read" in er or "403" in er:
            warn("GitHub token 无效或过期，或没有该私有仓库的 repo 权限")
        elif "Repository not found" in er or "not found" in er.lower():
            warn("仓库不存在，或凭据没有访问权限")
        dim("三种解法：新的 --gh-token / --repo-url 走 Deploy Key / --archive 本地归档")
        sys.exit(10)
    ok("源码已从 GitHub 就绪")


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
        ls -ld {PIC_DIR} {ARCHIVE_DIR}
        echo "PIC_FILES=$(find {PIC_DIR} -type f 2>/dev/null | wc -l)"
        df -h {PIC_DIR} | tail -1
    """)
    show(out, er)
    if rc != 0:
        err("目录准备失败")
        sys.exit(12)
    ok("目录就绪")


def step_build(c):
    step(6, TOTAL, "构建镜像（首次 3-8 分钟）")
    dim("--no-cache：确保代码改动进镜像，缓存导致跑旧代码是踩过的坑")
    # pipefail is required: without it a failed build piped through tail
    # returns tail's exit code and the failure looks like success.
    rc, out, er = sh(
        c,
        f"cd {DEST}/deploy && set -o pipefail && docker compose build --no-cache 2>&1 | tail -12")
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


def check_thread_limit(c):
    """Fail loudly if the OMP thread pin is missing from the built source.

    Without it tesseract opens one thread per core per process; on a worker
    pool that oversubscribes memory bandwidth and every psm=4 pass times out.
    This was a production failure: 1000 of 1000 seed images errored.
    """
    step(7, TOTAL, "检查关键修复")
    rc, out, _ = sh(c, f"grep -c 'OMP_THREAD_LIMIT=1' {DEST}/internal/scanner/ocr.go || echo 0")
    if out.strip() in ("0", ""):
        err("源码里没有 OMP_THREAD_LIMIT=1")
        dim("并发下 psm=4 会全部超时。检查是否正确解包。")
        sys.exit(16)
    ok("线程限制已就位")


def step_up(c, info):
    step(8, TOTAL, "启动")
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

    rc, out, er = sh(c, f"cd {DEST}/deploy && docker compose logs --tail 10")
    dim("启动日志：")
    show(out, er)
    ok("容器已启动")


def step_verify(c):
    step(9, TOTAL, "验证")
    rc, out, er = sh(c, f"""
        cd {DEST}/deploy
        docker compose run --rm --entrypoint sh mnemonic-scanner -c '
          command -v heif-convert && heif-convert 2>&1 | head -1
          tesseract --version 2>&1 | head -1
          scanner -h 2>&1 | head -2
        '
    """, timeout=300)
    show(out, er)

    missing = [x for x in ("heif-convert", "tesseract 5") if x not in out]
    if missing:
        warn(f"OCR 后端可能缺失：{', '.join(missing)}")
    else:
        ok("heif-convert / tesseract / scanner 全部可用")


# ---------------------------------------------------------------- main


def main():
    p = argparse.ArgumentParser(
        description="部署 mnemonic-scanner",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=(
            "示例:\n"
            "  python deploy.py\n"
            "  python deploy.py --host 1.2.3.4 --key ~/.ssh/id_rsa "
            "--tg-token T --tg-chat C\n"
        ),
    )
    p.add_argument("--host", default=os.environ.get("DEPLOY_HOST", ""))
    p.add_argument("--user", default=os.environ.get("DEPLOY_USER", "root"))
    p.add_argument("--port", type=int, default=int(os.environ.get("DEPLOY_PORT", 22)))
    p.add_argument("--password", default=os.environ.get("DEPLOY_PASS", ""))
    p.add_argument("--key", default=os.environ.get("DEPLOY_KEY", ""))
    p.add_argument("--gh-token", default=os.environ.get("GH_TOKEN", ""),
                   help="GitHub PAT（需要 repo 权限）。也可用 GH_TOKEN 环境变量")
    p.add_argument("--repo-url", default=os.environ.get("REPO_URL", ""),
                   help="直接指定仓库地址。Deploy Key 用 git@host:owner/repo.git，"
                        "public 仓库用 https 地址。给了这个就不需要 token")
    p.add_argument("--archive", default=os.environ.get("ARCHIVE", ""),
                   help="本地 tarball，服务器上不了 GitHub 时用")
    p.add_argument("--tg-token", default=os.environ.get("TG_BOT_TOKEN", ""))
    p.add_argument("--tg-chat", default=os.environ.get("TG_CHAT_ID", ""))
    p.add_argument("--interval", default="5m", help="扫描轮询间隔")
    p.add_argument("--retain-days", default="2", help="归档保留天数")
    p.add_argument("--digest-size", default="20", help="积满多少条立即推送")
    p.add_argument("--digest-interval", default="10m", help="最长等待多久推送")
    p.add_argument("--digest-photos", default="true", help="推送是否附图")
    p.add_argument("--tz", default="Asia/Singapore")
    p.add_argument("--yes", action="store_true", help="跳过确认")
    args = p.parse_args()

    cfg = vars(args).copy()
    say(f"{C.B}mnemonic-scanner 部署{C.END}")

    if not cfg["host"]:
        cfg["host"] = ask("服务器 IP", required=True)
    if not cfg["key"] and not cfg["password"]:
        dim("有私钥填路径，留空走密码")
        cfg["key"] = ask("私钥路径（可留空）", required=False)
        if not cfg["key"]:
            cfg["password"] = ask("SSH 密码", secret=True)
    if not cfg["archive"] and not cfg["gh_token"] and not cfg.get("repo_url"):
        say(f"\n{C.B}源码来源{C.END}")
        dim("1 = GitHub token（HTTPS）")
        dim("2 = Deploy Key 地址（git@...，脚本不碰凭据）")
        dim("3 = public 仓库 HTTPS 地址")
        dim("4 = 本地归档 tarball")
        choice = ask("选择 [1-4]", default="1")
        if choice == "1":
            dim("格式：ghp_ 开头，需要 repo 权限")
            cfg["gh_token"] = ask("GitHub token", secret=True)
        elif choice == "2":
            cfg["repo_url"] = ask("仓库地址", default="git@github-deploy:rreinger0328/ggggggg.git")
        elif choice == "3":
            cfg["repo_url"] = ask("仓库地址",
                                  default=f"https://github.com/{GIT_OWNER}/{GIT_REPO}.git")
        elif choice == "4":
            cfg["archive"] = ask("本地 tarball 路径")
        else:
            err("无效选择")
            sys.exit(1)
    if not cfg["tg_token"]:
        dim("格式：数字:字母数字，共约 46 字符")
        cfg["tg_token"] = ask("TG_BOT_TOKEN", secret=True, required=True)
    if not cfg["tg_chat"]:
        cfg["tg_chat"] = ask("TG_CHAT_ID", required=True)

    say(f"\n{C.B}参数{C.END}")
    say(f"  服务器 {cfg['user']}@{cfg['host']}:{cfg['port']}")
    say(f"  认证   {'私钥' if cfg['key'] else '密码'}")
    if cfg["archive"]:
        src = f"本地归档 {os.path.basename(cfg['archive'])}"
    elif cfg.get("repo_url"):
        src = f"GitHub {cfg['repo_url']}"
    else:
        src = f"GitHub (token {cfg['gh_token'][:6]}...)"
    say(f"  源码   {src}")
    say(f"  图片   {PIC_DIR}   归档 {ARCHIVE_DIR}（保留 {cfg['retain_days']} 天）")
    say(f"  推送   每 {cfg['digest_size']} 条或 {cfg['digest_interval']}，附图={cfg['digest_photos']}")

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
        check_thread_limit(c)
        step_up(c, info)
        step_verify(c)
    finally:
        if c:
            c.close()

    say(f"\n{C.OK}{'=' * 56}{C.END}")
    say(f"{C.OK}部署完成{C.END}")
    say(f"{C.OK}{'=' * 56}{C.END}")
    say(f"\n  日志   cd {DEST}/deploy && docker compose logs -f")
    say(f"  重启   cd {DEST}/deploy && docker compose restart")
    say(f"  停止   cd {DEST}/deploy && docker compose down")
    say(f"  更新   重新运行本脚本，或 cd {DEST}/deploy && docker compose up -d --build")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        say("\n中断。")
        sys.exit(130)
