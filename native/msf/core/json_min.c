#include "bf_msf_types.h"

static bool is_ws(char c) { return c == ' ' || c == '\t' || c == '\r' || c == '\n'; }

static size_t skip_ws(const char *s, size_t n, size_t i) {
    while (i < n && is_ws(s[i])) i++;
    return i;
}

static bool skip_string(const char *s, size_t n, size_t *io) {
    size_t i = *io;
    if (i >= n || s[i] != '"') return false;
    i++;
    while (i < n) {
        char c = s[i++];
        if (c == '"') { *io = i; return true; }
        if (c == '\\') { if (i >= n) return false; i++; }
    }
    return false;
}

static bool skip_value(const char *s, size_t n, size_t *io, int depth) {
    if (depth > 8) return false;
    size_t i = skip_ws(s, n, *io);
    if (i >= n) return false;
    if (s[i] == '"') { *io = i; return skip_string(s, n, io); }
    if (s[i] == '{' || s[i] == '[') {
        char end = (s[i] == '{') ? '}' : ']';
        i = skip_ws(s, n, i + 1u);
        if (i < n && s[i] == end) { *io = i + 1u; return true; }
        while (i < n) {
            if (end == '}') {
                if (!skip_string(s, n, &i)) return false;
                i = skip_ws(s, n, i);
                if (i >= n || s[i] != ':') return false;
                i++;
            }
            if (!skip_value(s, n, &i, depth + 1)) return false;
            i = skip_ws(s, n, i);
            if (i < n && s[i] == ',') { i = skip_ws(s, n, i + 1u); continue; }
            if (i < n && s[i] == end) { *io = i + 1u; return true; }
            return false;
        }
        return false;
    }
    while (i < n && !is_ws(s[i]) && s[i] != ',' && s[i] != '}' && s[i] != ']') i++;
    *io = i;
    return true;
}

static bool find_key(const char *s, size_t n, const char *key, size_t *val_pos) {
    if (!s || !key) return false;
    size_t klen = bf_strlen(key);
    size_t i = skip_ws(s, n, 0u);
    if (i >= n || s[i] != '{') return false;
    i = skip_ws(s, n, i + 1u);
    while (i < n && s[i] != '}') {
        size_t ks = i;
        if (!skip_string(s, n, &i)) return false;
        bool match = ((i - ks - 2u) == klen) && (bf_memcmp(s + ks + 1u, key, klen) == 0);
        i = skip_ws(s, n, i);
        if (i >= n || s[i] != ':') return false;
        i = skip_ws(s, n, i + 1u);
        if (match) { *val_pos = i; return true; }
        if (!skip_value(s, n, &i, 1)) return false;
        i = skip_ws(s, n, i);
        if (i < n && s[i] == ',') i = skip_ws(s, n, i + 1u);
    }
    return false;
}

bool bf_json_get_str(const char *json, size_t len, const char *key, char *out, size_t cap, size_t *out_len) {
    size_t i = 0;
    if (!out || cap == 0u || !find_key(json, len, key, &i)) return false;
    if (i >= len || json[i] != '"') return false;
    i++;
    size_t w = 0;
    while (i < len) {
        char c = json[i++];
        if (c == '"') { out[w] = '\0'; if (out_len) *out_len = w; return true; }
        if (c == '\\') {
            if (i >= len) return false;
            char e = json[i++];
            if (e == '"' || e == '\\' || e == '/') c = e;
            else if (e == 'n') c = '\n';
            else if (e == 'r') c = '\r';
            else if (e == 't') c = '\t';
            else return false;
        }
        if (w + 1u >= cap) return false;
        out[w++] = c;
    }
    return false;
}

bool bf_json_get_i64(const char *json, size_t len, const char *key, int64_t *out) {
    size_t i = 0;
    if (!out || !find_key(json, len, key, &i) || i >= len) return false;
    bool neg = false;
    if (json[i] == '-') { neg = true; i++; }
    if (i >= len || json[i] < '0' || json[i] > '9') return false;
    uint64_t v = 0;
    while (i < len && json[i] >= '0' && json[i] <= '9') {
        uint64_t d = (uint64_t)(json[i++] - '0');
        if (v > (UINT64_MAX - d) / 10u) return false;
        v = v * 10u + d;
    }
    if (neg) {
        if (v > (uint64_t)INT64_MAX + 1u) return false;
        *out = (v == (uint64_t)INT64_MAX + 1u) ? INT64_MIN : -(int64_t)v;
    } else {
        if (v > (uint64_t)INT64_MAX) return false;
        *out = (int64_t)v;
    }
    return true;
}

bool bf_json_get_bool(const char *json, size_t len, const char *key, bool *out) {
    size_t i = 0;
    if (!out || !find_key(json, len, key, &i)) return false;
    if (len - i >= 4u && bf_memcmp(json + i, "true", 4u) == 0) { *out = true; return true; }
    if (len - i >= 5u && bf_memcmp(json + i, "false", 5u) == 0) { *out = false; return true; }
    return false;
}
