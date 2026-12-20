"""Rewrite unary logical-not on simple operands to (operand == 0).

TIGRESS Virtualize (bundled Gcc Windows machine model) crashes on LNot of a
pointer type (TreeCodeCIL2Tree.vUnop.arithmeticVersionOf: char *). For any
scalar, !x is exactly (x == 0), so rewriting is semantics-preserving and lets
pointer-heavy functions be virtualized. Preprocessor lines, strings and
comments are left untouched; !(expr) and != are left alone.
"""
import sys

IDENT = set('abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_')

def skip_ws(s, i):
    while i < len(s) and s[i] in ' \t\r\n':
        i += 1
    return i

def parse_operand(s, i):
    """Return end index of a simple unary/postfix operand starting at i, or -1."""
    j = skip_ws(s, i)
    # prefix unary ops (not logical-not; !(x) stays untouched)
    while j < len(s) and s[j] in '*&-+~':
        j = skip_ws(s, j + 1)
    if j >= len(s):
        return -1
    c = s[j]
    if c in IDENT:
        while j < len(s) and s[j] in IDENT:
            j += 1
    elif c.isdigit():
        while j < len(s) and s[j] in IDENT + '.':
            j += 1
    else:
        return -1
    # postfix: calls, subscripts, member access
    while True:
        k = skip_ws(s, j)
        if k >= len(s):
            break
        c = s[k]
        if c == '(' or c == '[':
            close = ')' if c == '(' else ']'
            depth = 0
            m = k
            while m < len(s):
                if s[m] == c:
                    depth += 1
                elif s[m] == close:
                    depth -= 1
                    if depth == 0:
                        m += 1
                        break
                elif s[m] in '"\'':
                    q = s[m]
                    m += 1
                    while m < len(s):
                        if s[m] == '\\':
                            m += 2
                            continue
                        if s[m] == q:
                            break
                        m += 1
                m += 1
            if depth != 0:
                return -1
            j = m
        elif c == '.' or s.startswith('->', k):
            k += 1 if c == '.' else 2
            k = skip_ws(s, k)
            if k >= len(s) or s[k] not in IDENT:
                break
            j = k
            while j < len(s) and s[j] in IDENT:
                j += 1
        else:
            break
    return j

def convert_line(line):
    if line.lstrip().startswith('#'):
        return line
    out = []
    i = 0
    n = len(line)
    while i < n:
        c = line[i]
        if c == '"' or c == "'":
            q = c
            j = i + 1
            while j < n:
                if line[j] == '\\':
                    j += 2
                    continue
                if line[j] == q:
                    j += 1
                    break
                j += 1
            out.append(line[i:j])
            i = j
            continue
        if c == '/' and i + 1 < n and line[i + 1] == '/':
            out.append(line[i:])
            break
        if c == '/' and i + 1 < n and line[i + 1] == '*':
            j = line.find('*/', i + 2)
            j = n if j < 0 else j + 2
            out.append(line[i:j])
            i = j
            continue
        if c == '!' and not (i + 1 < n and line[i + 1] == '='):
            end = parse_operand(line, i + 1)
            if end > i + 1:
                operand = line[i + 1:end].strip()
                out.append('(' + operand + ' == 0)')
                i = end
                continue
        out.append(c)
        i += 1
    return ''.join(out)

def convert(src):
    return ''.join(convert_line(l) for l in src.splitlines(True))

if __name__ == '__main__':
    src = open(sys.argv[1], encoding='utf-8', errors='replace').read()
    open(sys.argv[2], 'w', encoding='utf-8', newline='\n').write(convert(src))
    print('not_to_eq written', sys.argv[2])
