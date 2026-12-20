import re, sys

IDENT_RE = re.compile(r'[A-Za-z_]\w*')

def tokenize(src):
    toks=[]; i=0; n=len(src)
    while i<n:
        c=src[i]
        if c=='"' or c=="'":
            q=c; j=i+1
            while j<n:
                if src[j]=='\\': j+=2; continue
                if src[j]==q: j+=1; break
                j+=1
            toks.append(('s',src[i:j])); i=j; continue
        if c=='/' and i+1<n and src[i+1]=='/':
            j=src.find('\n',i); j=n if j<0 else j
            toks.append(('c',src[i:j])); i=j; continue
        if c=='/' and i+1<n and src[i+1]=='*':
            j=src.find('*/',i+2); j=n if j<0 else j+2
            toks.append(('c',src[i:j])); i=j; continue
        m=IDENT_RE.match(src, i)
        if m:
            toks.append(('i',m.group(0))); i=m.end(); continue
        if c.isspace():
            j=i
            while j<n and src[j].isspace(): j+=1
            toks.append(('w',src[i:j])); i=j; continue
        toks.append(('o',c)); i+=1
    return toks

def next_ident(toks, i):
    for j in range(i, len(toks)):
        t,v = toks[j]
        if t=='i': return j
        if t in ('s','c','o'): return None
    return None

def widen(src):
    toks=tokenize(src); out=[]; i=0
    while i < len(toks):
        t,v = toks[i]
        if t=='i' and v=='unsigned':
            j = next_ident(toks, i+1)
            if j is not None and toks[j][1]=='long':
                k = next_ident(toks, j+1)
                if k is not None and toks[k][1]=='long':
                    out.extend(toks[i:k+1]); i=k+1; continue
                out.extend(toks[i:j+1]); out.append(('i',' long')); i=j+1; continue
        if t=='i' and v=='long':
            j = next_ident(toks, i+1)
            nxt = toks[j][1] if j is not None else ''
            if nxt=='double':
                out.extend(toks[i:j+1]); i=j+1; continue
            if nxt=='long':
                k = next_ident(toks, j+1)
                if k is None:
                    out.extend(toks[i:]); i=len(toks); continue
                out.extend(toks[i:k+1]); i=k+1; continue
            out.append(('i','long long')); i+=1; continue
        out.append(toks[i]); i+=1
    return ''.join(v for _,v in out)

if __name__=='__main__':
    s=open(sys.argv[1],encoding='utf-8',errors='replace').read()
    open(sys.argv[2],'w',encoding='utf-8',newline='\n').write(widen(s))
    print('widened')
