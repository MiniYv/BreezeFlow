#!/usr/bin/env python3
"""
preprocess_goq.py — 用服务器上的 GNU objcopy 预处理 goq 的 c-archive (.a)，
使其可被单 SO 内嵌：

  1. --globalize-symbol=_rt0_amd64_linux_lib (及 _rt0_amd64_lib, runtime.libInit)
     → C 侧能 extern 引用 runtime 入口，登录后手动 boot。
  2. --rename-section .init_array=.bf_goq_init
     → goq 的 .init_array 不再被 loader 自动执行（避免加载时启动 Go runtime）。

用法:
  python3 preprocess_goq.py <input.a> <output.a>

流程: 上传 input.a 到服务器 → objcopy 两步预处理 → 下载 output.a。
依赖服务器 (203.0.113.10) 的 GNU objcopy 2.44。
"""
import sys, re, os, tempfile
import paramiko

HOST = '203.0.113.10'
PORT = 22
USER = 'root'
HELPER = r'<local path to .ssh_run.py>'
REMOTE_DIR = '/tmp/goq-preprocess'

GLOBALIZE = ['_rt0_amd64_linux_lib', '_rt0_amd64_lib', 'runtime.libInit']


def read_password():
    text = open(HELPER, encoding='utf-8').read()
    m = re.search(r'^PASS = ["\']([^"\']+)["\']$', text, re.M)
    if not m:
        raise RuntimeError('cannot parse password from .ssh_run.py')
    return m.group(1)


def main():
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(2)
    src = os.path.abspath(sys.argv[1])
    dst = os.path.abspath(sys.argv[2])
    if not os.path.exists(src):
        raise SystemExit(f'input not found: {src}')

    pw = read_password()
    c = paramiko.SSHClient()
    c.set_missing_host_key_policy(paramiko.AutoAddPolicy())
    c.connect(HOST, port=PORT, username=USER, password=pw, timeout=20)

    sftp = c.open_sftp()
    try:
        sftp.mkdir(REMOTE_DIR)
    except IOError:
        pass

    remote_in = f'{REMOTE_DIR}/in.a'
    remote_mid = f'{REMOTE_DIR}/mid.a'
    remote_out = f'{REMOTE_DIR}/out.a'

    print(f'uploading {src} ...')
    sftp.put(src, remote_in)

    # 第一步: 全局化符号
    gargs = ' '.join(f'--globalize-symbol={s}' for s in GLOBALIZE)
    cmd = (f'objcopy {gargs} {remote_in} {remote_mid} '
           f'&& objcopy --rename-section .init_array=.bf_goq_init {remote_mid} {remote_out} '
           f'&& echo PREPROCESS_OK')
    print('running objcopy on server ...')
    stdin, stdout, stderr = c.exec_command(cmd, timeout=120)
    out = stdout.read().decode('utf-8', 'replace')
    err = stderr.read().decode('utf-8', 'replace')
    if 'PREPROCESS_OK' not in out:
        print('objcopy failed:', out, err)
        raise SystemExit(1)
    print('  globalized:', ', '.join(GLOBALIZE))
    print('  renamed: .init_array -> .bf_goq_init')

    print(f'downloading -> {dst} ...')
    sftp.get(remote_out, dst)

    # 清理服务器临时文件
    c.exec_command(f'rm -f {remote_in} {remote_mid} {remote_out}')

    sftp.close()
    c.close()
    print(f'OK: {dst} ({os.path.getsize(dst)} bytes)')


if __name__ == '__main__':
    main()
