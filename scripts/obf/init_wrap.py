"""Wrap a virtualized init_thread so TIGRESS_init runs before its VM starts.

All TIGRESS bytecode arrays (including init_thread's own) are filled by the
renamed main (bf_tigress_init). A virtualized init_thread cannot call that
initializer from inside its own VM, so rename the transformed body to
bf_init_body and emit a plain wrapper named init_thread that initializes
first, then runs the body. Preprocessor/strings/comments are untouched except
for the two exact text edits.
"""
import re, sys

INIT_LINE = "void *bf_init_base = g_module_base; bf_tigress_init(0, 0, 0); g_module_base = bf_init_base;"

WRAPPER = """

/* Plain wrapper: initialize TIGRESS VM tables before entering the virtualized
 * startup body (the VM needs its bytecode initialized first). */
static DWORD WINAPI init_thread(LPVOID p) {
    void *bf_init_base = g_module_base;
    bf_tigress_init(0, 0, 0);
    g_module_base = bf_init_base;
    return bf_init_body(p);
}
"""

def find_func_def(s, name):
    pat = re.compile(r'(?m)^[^\n;{}]*\b' + re.escape(name) + r'\s*\([^;{}]*\)\s*\{')
    m = pat.search(s)
    if not m:
        return None
    start = m.start()
    i = m.end() - 1; depth = 0; instr = None; esc = False; linecom = False; blkcom = False
    while i < len(s):
        c = s[i]; n = s[i+1] if i+1 < len(s) else ''
        if linecom:
            if c == '\n': linecom = False
        elif blkcom:
            if c == '*' and n == '/': blkcom = False; i += 1
        elif instr:
            if esc: esc = False
            elif c == '\\': esc = True
            elif c == instr: instr = None
        else:
            if c == '/' and n == '/': linecom = True; i += 1
            elif c == '/' and n == '*': blkcom = True; i += 1
            elif c in ('"', "'"): instr = c
            elif c == '{': depth += 1
            elif c == '}':
                depth -= 1
                if depth == 0:
                    return (start, i+1)
        i += 1
    return None

def main():
    src, out = sys.argv[1], sys.argv[2]
    s = open(src, encoding='utf-8', errors='replace').read()
    # remove the postprocess-inserted TIGRESS init call from the body
    idx = s.find(INIT_LINE)
    if idx < 0:
        raise SystemExit('init line not found')
    r = find_func_def(s, 'init_thread')
    if not r:
        raise SystemExit('init_thread definition not found')
    # assert the line is inside the init_thread body
    if not (r[0] <= idx < r[1]):
        raise SystemExit('init line is not inside init_thread')
    s = s.replace(INIT_LINE, '/* tigress init moved to wrapper */', 1)
    # rename definition and declarations to bf_init_body
    r = find_func_def(s, 'init_thread')
    a, b = r
    body = s[a:b]
    body = re.sub(r'\binit_thread\b', 'bf_init_body', body, count=1)
    s = s[:a] + body + s[b:]
    s = s + WRAPPER
    open(out, 'w', encoding='utf-8', newline='\n').write(s)
    print('init_wrap written', out)

if __name__ == '__main__':
    main()
