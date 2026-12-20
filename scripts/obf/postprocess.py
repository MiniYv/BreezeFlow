import re, sys

def find_func_def(s, name):
    # find definition of function name starting at line boundary, return (start,end)
    pat = re.compile(r'(?m)^[^\n;{}]*\b' + re.escape(name) + r'\s*\([^;{}]*\)\s*\{')
    m = pat.search(s)
    if not m: return None
    start = m.start()
    # brace match from m.end()-1
    i = m.end()-1; depth=0; instr=None; esc=False; linecom=False; blkcom=False
    while i < len(s):
        c=s[i]; n=s[i+1] if i+1<len(s) else ''
        if linecom:
            if c=='\n': linecom=False
        elif blkcom:
            if c=='*' and n=='/': blkcom=False; i+=1
        elif instr:
            if esc: esc=False
            elif c=='\\': esc=True
            elif c==instr: instr=None
        else:
            if c=='/' and n=='/': linecom=True; i+=1
            elif c=='/' and n=='*': blkcom=True; i+=1
            elif c in ('"',"'"): instr=c
            elif c=='{': depth+=1
            elif c=='}':
                depth-=1
                if depth==0: return (start,i+1)
        i+=1
    return None

def remove_func(s,name):
    r=find_func_def(s,name)
    if not r: return s
    # remove preceding declaration too if any
    a,b=r
    s=s[:a]+s[b:]
    s=re.sub(r'(?m)^[^\n]*\b'+re.escape(name)+r'\s*\([^;{}]*\)\s*;\s*\n','',s)
    return s

def insert_at_body(s, fname, call):
    r=find_func_def(s, fname)
    if not r: return s
    p=s.find('{', r[0], r[1])
    if p < 0: return s
    return s[:p+1] + '\n    ' + call + '\n' + s[p+1:]

def process(src_obf, src_clean, kind):
    s=open(src_obf,encoding='utf-8',errors='replace').read()
    lines=s.splitlines(True)
    # find first declaration marker, drop tigress metadata/pragmas before it
    first=None
    for i,l in enumerate(lines):
        if l.startswith('/* BEGIN '):
            first=i; break
    if first is not None:
        lines=lines[first:]
    keepname='breeze-v8.c' if kind=='win' else 'breeze_linux.c'
    out=[]; i=0
    while i<len(lines):
        l=lines[i]
        m=re.search(r'/\* BEGIN [^\n]* LOC=([^*]+)\*/', l)
        if m:
            loc=m.group(1)
            external = (not loc.startswith('UNKNOWN') and keepname not in loc)
            if external and not re.search(r'\b\w+___\d+\b', l):
                j=i+1
                while j<len(lines) and '/* END ' not in lines[j]:
                    j+=1
                i=j+1
                continue
        if l.startswith('#line'):
            i+=1; continue
        out.append(l); i+=1
    s=''.join(out)
    s=re.sub(r'\bmain\s*\(', 'bf_tigress_init(', s)
    if kind=='win':
        s=re.sub(r'(?s)/\* BEGIN FUNCTION-(?:DEF|DECL) __debugbreak .*?/\* END FUNCTION-(?:DEF|DECL) __debugbreak .*?\*/\n?', '', s)
    if kind=='win':
        c=open(src_clean,encoding='utf-8').read()
        for name in ['bf_x_clear_exc','bf_x_get_ref','bf_x_delete_ref','bf_x_open_scope','bf_x_get_undefined','bf_x_close_scope']:
            ro=find_func_def(s,name); rc=find_func_def(c,name)
            if ro and rc:
                s=s[:ro[0]]+c[rc[0]:rc[1]]+s[ro[1]:]
        preamble=open('native/qqhook/breeze-v8.c',encoding='utf-8').read().split('static size_t bf_strlen')[0]
        shim='''
unsigned int bf_rand_state = 1;
int rand(void) { bf_rand_state = bf_rand_state * 1103515245u + 12345u; return (int)((bf_rand_state >> 16) & 0x7fff); }
void srand(unsigned int seed) { bf_rand_state = seed; }

'''
        s=insert_at_body(s, 'DllMain', 'bf_tigress_init(0, 0, 0);')
        s=preamble+shim+s
    else:
        c=open(src_clean,encoding='utf-8').read()
        m=re.search(r'(?s)^.*?#include <time.h>\n', c)
        s=insert_at_body(s, 'bf_init', 'bf_tigress_init(0, 0, 0);')
        s=(m.group(0) if m else '#define _GNU_SOURCE\n')+s
        s=re.sub(r'(?m)^(static void bf_init\(void\))\s*$', r'\1 __attribute__((__constructor__))', s, count=1)
    return s

if __name__=='__main__':
    src_obf, src_clean, kind, out = sys.argv[1:5]
    open(out,'w',encoding='utf-8',newline='\n').write(process(src_obf,src_clean,kind))
    print('wrote',out)
