# BreezeFlow Native MSF Bridge (`native/msf`)

Pure open-source, zero-dependency C11 native MSF bridge and injector layer for BreezeFlow.

## Architecture

- **`include/`**: Public ABI and wire headers.
  - `ams1_frame.h`: AMS1 48-byte Little-Endian binary frame header, flags, pre-auth whitelist limits, and open-source opcodes (`HELLO`, `AUTH_REQ`, `AUTH_OK`, `STATE_UPDATE`, `PING`, `PONG`, `DETACH`, `DETACH_OK`, `DETACH_BUSY`, `DIAG_DUMP`, `SEND_SSO`, `SEND_ACK`, `SEND_REPLY`, `RECV_PACKET`, `QUEUE_OVERFLOW`, `ERROR`).
  - `bf_msf_types.h`, `bf_msf_platform.h`, `bf_msf_hook.h`, `bf_msf_stl_abi.h`, `bf_msf_adapter.h`: Cross-platform types, error codes, hook engine, STL reader, and adapter contracts.
- **`core/`**: Platform-independent C11 core.
  - `sha256.h` & `hmac.h`: Standalone RFC 6234 SHA-256 (`sha256_init`/`update`/`final`, `hex_decode`, `ct_eq`) and RFC 2104 HMAC-SHA256.
  - `frame.c`, `crypto_gate.c`, `ipc_server.c`, `json_min.c`: AMS1 48B framing, 97-byte domain-separated mutual HMAC-SHA256 authentication, rate limiting (5 failures / 10s -> 2s cooldown), and zero-drop reconnect eviction.
  - `mpsc_ring.c` & `pending_table.c`: Bounded-spin MPSC ring (512 slots / 32 MiB byte arena, `drop-newest` + 200 ms `QUEUE_OVERFLOW` throttling, never blocks host threads) and static 1024-slot RPC correlation table.
  - `trampoline.c`, `isa_x64.c`, `isa_arm64.c`, `hde64/`: W^X-safe trampoline hook engine with thread suspension, PC/RIP guard checks, atomic `active_refs` drain-before-unload, x86-64 HDE64 instruction relocation, and ARM64 relocation with BTI `jc` support.
  - `discovery.c`, `stl_abi.c`, `ops_legacy.c`, `ops_core.c`, `recv_hook.c`, `msf_dispatch.c`, `lifecycle.c`: Zero-hardcoded-RVA symbol/vtable/singleton discovery, cross-compiler STL safe readers (MSVC / libstdc++ / Chromium libc++), `fu2::abi_400<16>` callback bridge, and full bridge lifecycle.
- **`platform/`**: OS-specific backends.
  - Windows (`entry_win.c`, `win_pe.c`, `win_os.c`, `ipc_win.c`, `fs_sec_win.c`, `msf_*.def`): Pure freestanding `/nodefaultlib` C11, PE64 `.pdata` + MSVC 3-hop RTTI, Named Pipes with `FILE_FLAG_FIRST_PIPE_INSTANCE | PIPE_REJECT_REMOTE_CLIENTS` and Protected User-SID DACL.
  - Linux (`entry_linux.c`, `linux_elf.c`, `linux_os.c`, `ipc_unix.c`, `fs_sec_linux.c`): Hardened `-fstack-protector-strong -D_FORTIFY_SOURCE=2 -Wl,-z,relro,-z,now,-z,noexecstack`, ELF64 `dl_iterate_phdr` + `.eh_frame_hdr` + Itanium RTTI, AF_UNIX sockets with `sun_path <= 107B`, `0600` permissions, and `SO_PEERCRED` peer UID enforcement.
- **`injector/`**: Cross-platform process injectors (`inject_win.c`, `inject_linux.c`).
  - Handoff JSON is delivered strictly via `stdin` (zero argv/env credential leakage), rewritten in-place for `spawn` mode (`"pid":0` + `__PID__` placeholders), and deleted immediately after load.
  - Runtime directory override uses `BF_MSF_RUNTIME_DIR`.

## Wire Compatibility

100% byte-compatible with Go `internal/msf/ams`:
- Magic `"AMS1"`, version `1`, 48-byte Little-Endian frame header (`reserved == 0`, unknown flags rejected).
- 97-byte mutual HMAC-SHA256 transcript (`"AMS1-AUTH-CLIENT-v1\0"` / `"AMS1-AUTH-SERVER-v1\0"` + `pid:u32le` + `gen:u64le` + `channel:u8` + `server_nonce:32B` + `client_nonce:32B`).
- Token is never transmitted in plaintext over IPC endpoints.

## Building & Testing

### Windows (LLVM `clang-cl` + `lld-link` + `llvm-dlltool`, zero MSVC CRT required)

```powershell
# Run pure-C unit smoke tests (builds & cleans up in system temp dir)
powershell -NoProfile -ExecutionPolicy Bypass -File native/msf/build.ps1 -Test

# Build x64 and arm64 bridge DLL + injector EXE into a custom output directory
powershell -NoProfile -ExecutionPolicy Bypass -File native/msf/build.ps1 -Arch all -OutDir dist/native/msf
```

Set `BF_LLVM_BIN` if LLVM is installed outside standard locations or `PATH`.

### Linux (`gcc` or `clang`, plus `aarch64-linux-gnu-gcc` or `--arm64-sysroot` for ARM64)

```bash
# Run pure-C unit smoke tests
bash native/msf/build.sh --test

# Build x64 (or all) bridge SO + injector binary
bash native/msf/build.sh --arch x64 --out-dir dist/native/msf
```

> Compiled binaries are build artifacts and must not be committed to git.
