#!/usr/bin/env bash
set -euo pipefail

MSF_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${MSF_ROOT}/../.." && pwd)"

ARCH="all"
OUT_DIR="${REPO_ROOT}/dist/native/msf"
ARM64_SYSROOT="${BF_ARM64_SYSROOT:-}"
VERIFY_ONLY=0
RUN_TEST=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --arch) ARCH="$2"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    --arm64-sysroot) ARM64_SYSROOT="$2"; shift 2 ;;
    --verify-only) VERIFY_ONLY=1; shift ;;
    --test) RUN_TEST=1; shift ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done

case "${ARCH}" in
  x64|arm64|all) ;;
  *) echo "Invalid --arch: ${ARCH} (expected x64|arm64|all)" >&2; exit 2 ;;
esac

pick_cc() {
  local target_arch="$1"
  if [[ "${target_arch}" == "x64" ]]; then
    for cand in gcc clang cc; do
      if command -v "${cand}" >/dev/null 2>&1; then
        echo "${cand}"
        return 0
      fi
    done
    echo "Missing Linux x64 C compiler (gcc/clang)" >&2
    return 1
  fi
  if command -v aarch64-linux-gnu-gcc >/dev/null 2>&1; then
    echo "aarch64-linux-gnu-gcc"
    return 0
  fi
  if command -v clang >/dev/null 2>&1 && [[ -n "${ARM64_SYSROOT}" && -d "${ARM64_SYSROOT}" ]]; then
    echo "clang --target=aarch64-linux-gnu --sysroot=${ARM64_SYSROOT} -fuse-ld=lld"
    return 0
  fi
  echo "Missing Linux arm64 toolchain (install aarch64-linux-gnu-gcc or pass --arm64-sysroot)" >&2
  return 1
}

if [[ "${RUN_TEST}" -eq 1 ]]; then
  CC_BIN="$(pick_cc x64)"
  TMP_DIR="$(mktemp -d)"
  trap 'rm -rf "${TMP_DIR}"' EXIT
  CFLAGS=(-std=c11 -O2 -Wall -Wextra -Werror -Wno-unused-function "-I${MSF_ROOT}/include" "-I${MSF_ROOT}/core")
  HDE_OBJ="${TMP_DIR}/hde64.o"
  ${CC_BIN} -std=c11 -O2 -w -c "${MSF_ROOT}/core/hde64/hde64.c" -o "${HDE_OBJ}"
  TEST_SRCS=(
    core/crt_mem.c core/module_range.c core/frame.c core/crypto_gate.c
    core/json_min.c core/mpsc_ring.c core/pending_table.c core/ipc_server.c
    core/trampoline.c core/isa_x64.c core/isa_arm64.c core/msf_dispatch.c
    core/stl_abi.c core/discovery.c core/ops_legacy.c core/ops_core.c
    core/recv_hook.c platform/win_pe.c platform/linux_elf.c platform/fs_sec_linux.c
    tests/test_smoke.c
  )
  FULL_SRCS=()
  for rel in "${TEST_SRCS[@]}"; do FULL_SRCS+=("${MSF_ROOT}/${rel}"); done
  ${CC_BIN} "${CFLAGS[@]}" "${FULL_SRCS[@]}" "${HDE_OBJ}" -o "${TMP_DIR}/bf-msf-smoke" -lpthread
  "${TMP_DIR}/bf-msf-smoke"
  exit 0
fi

if [[ "${ARCH}" == "all" ]]; then
  ARCHES=(x64 arm64)
else
  ARCHES=("${ARCH}")
fi

mkdir -p "${OUT_DIR}"

CORE_SRCS=(
  core/crt_mem.c core/module_range.c core/frame.c core/crypto_gate.c
  core/json_min.c core/mpsc_ring.c core/pending_table.c core/ipc_server.c
  core/trampoline.c core/msf_dispatch.c core/discovery.c core/stl_abi.c
  core/ops_legacy.c core/ops_core.c core/recv_hook.c core/lifecycle.c
)
PLAT_SRCS=(
  platform/entry_linux.c platform/linux_elf.c platform/linux_os.c
  platform/ipc_unix.c platform/fs_sec_linux.c
)

if [[ "${VERIFY_ONLY}" -eq 0 ]]; then
  declare -A CC_MAP
  for a in "${ARCHES[@]}"; do
    CC_MAP["${a}"]="$(pick_cc "${a}")"
  done

  TMP_DIR="$(mktemp -d)"
  trap 'rm -rf "${TMP_DIR}"' EXIT

  HARDEN=(-std=c11 -O2 -fstack-protector-strong -D_FORTIFY_SOURCE=2 -Wall -Wextra -Werror -Wno-unused-function "-I${MSF_ROOT}/include" "-I${MSF_ROOT}/core")
  LDFLAGS=(-Wl,-z,relro,-z,now -Wl,-z,noexecstack)

  for a in "${ARCHES[@]}"; do
    read -r -a CC_CMD <<< "${CC_MAP[${a}]}"
    EXTRA=()
    if [[ "${a}" == "arm64" ]]; then
      EXTRA+=(-mbranch-protection=standard)
    fi

    OBJS=()
    for rel in "${CORE_SRCS[@]}" "${PLAT_SRCS[@]}"; do
      obj="${TMP_DIR}/${a}-$(echo "${rel}" | tr '/.' '__').o"
      "${CC_CMD[@]}" "${HARDEN[@]}" "${EXTRA[@]}" -fPIC -fvisibility=hidden -c "${MSF_ROOT}/${rel}" -o "${obj}"
      OBJS+=("${obj}")
    done

    if [[ "${a}" == "arm64" ]]; then
      obj="${TMP_DIR}/${a}-isa_arm64.o"
      "${CC_CMD[@]}" "${HARDEN[@]}" "${EXTRA[@]}" -fPIC -fvisibility=hidden -c "${MSF_ROOT}/core/isa_arm64.c" -o "${obj}"
      OBJS+=("${obj}")
    else
      hde_obj="${TMP_DIR}/${a}-hde64.o"
      "${CC_CMD[@]}" -std=c11 -O2 -w -fPIC -fvisibility=hidden -c "${MSF_ROOT}/core/hde64/hde64.c" -o "${hde_obj}"
      isa_obj="${TMP_DIR}/${a}-isa_x64.o"
      "${CC_CMD[@]}" "${HARDEN[@]}" "${EXTRA[@]}" -fPIC -fvisibility=hidden -c "${MSF_ROOT}/core/isa_x64.c" -o "${isa_obj}"
      OBJS+=("${hde_obj}" "${isa_obj}")
    fi

    SO_OUT="${OUT_DIR}/libbf-msf-bridge-${a}.so"
    "${CC_CMD[@]}" "${EXTRA[@]}" -shared -fPIC -fvisibility=hidden "${LDFLAGS[@]}" "${OBJS[@]}" -o "${SO_OUT}" -ldl -lpthread
    echo "OK:${SO_OUT}"

    EXE_OUT="${OUT_DIR}/bf-msf-inject-${a}"
    "${CC_CMD[@]}" "${HARDEN[@]}" "${EXTRA[@]}" -fPIE -pie "${LDFLAGS[@]}" \
      "${MSF_ROOT}/injector/inject_linux.c" "${MSF_ROOT}/platform/fs_sec_linux.c" -o "${EXE_OUT}"
    echo "OK:${EXE_OUT}"
  done
fi

MANIFEST="${OUT_DIR}/bf-msf-manifest.json"
{
  printf '{\n  "schema_version": 1,\n  "platform": "linux",\n  "artifacts": [\n'
  first=1
  for a in "${ARCHES[@]}"; do
    for pair in "libbf-msf-bridge-${a}.so:bridge" "bf-msf-inject-${a}:injector"; do
      name="${pair%%:*}"
      kind="${pair##*:}"
      fp="${OUT_DIR}/${name}"
      if [[ ! -f "${fp}" ]]; then
        echo "Missing artifact: ${fp}" >&2
        exit 1
      fi
      sz="$(stat -c%s "${fp}")"
      sha="$(sha256sum "${fp}" | awk '{print toupper($1)}')"
      if [[ "${first}" -eq 0 ]]; then printf ',\n'; fi
      first=0
      printf '    {"name": "%s", "arch": "%s", "kind": "%s", "size": %s, "sha256": "%s"}' "${name}" "${a}" "${kind}" "${sz}" "${sha}"
    done
  done
  printf '\n  ]\n}\n'
} > "${MANIFEST}"
echo "OK:${MANIFEST}"
