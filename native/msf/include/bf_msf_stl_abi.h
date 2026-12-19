#ifndef BF_MSF_STL_ABI_H
#define BF_MSF_STL_ABI_H

#include "bf_msf_platform.h"

typedef enum BfStlAbiKind {
    BF_STL_UNKNOWN   = 0,
    BF_STL_MSVC      = 1,
    BF_STL_LIBSTDCXX = 2,
    BF_STL_LIBCXX    = 3
} BfStlAbiKind;

typedef struct BfBytesView {
    uintptr_t ptr;
    size_t    len;
} BfBytesView;

typedef struct BfStlOps {
    BfStlAbiKind kind;
    bool (*read_string)(const BfMsfPlatform *plat, uintptr_t obj_addr,
                        size_t max_len, BfBytesView *out);
    bool (*read_vector)(const BfMsfPlatform *plat, uintptr_t obj_addr,
                        size_t max_len, BfBytesView *out);
} BfStlOps;

#endif
