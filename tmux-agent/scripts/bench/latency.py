#!/usr/bin/env python3
"""Times what the user sees: from a key or an agent's hook to the change on
an attached client's screen.

    latency.py PART      PART: nav (moves between windows with the panel open),
                         icons (the flags' glyphs), rest (every other slow action)

It builds the binaries of this checkout, starts a private tmux server with
stub agents (its own HOME and XDG folders), and prints each action's median,
p90 and worst in ms; the last line is the part's metric, in ms.

BENCH_DATA is a folder with a tmux.conf, its palette.conf and state/, a copy
of a tmux-agent state folder (dash). BENCH_OUT is a file that gets every
sample as JSON lines. Run each as one sample of a measurement:

    jobgate run --exclusive -- env BENCH_DATA=... latency.py nav
"""
import codecs, fcntl, json, os, pty, re, select, shutil, signal, statistics as S, struct, subprocess, sys, tempfile, termios, time
HERE=os.path.dirname(os.path.abspath(__file__))
ROOT=os.path.abspath(HERE+'/../../..')
DATA=os.environ.get('BENCH_DATA','')
W,H=272,51
N=20
class Screen:
    """Enough of xterm for what tmux 3.8 writes."""
    P=re.compile(r'\x1b\[([?>=<]?)([0-9;:]*)([ !"$\']?)([@-~])|\x1b[\]PX^_].*?(?:\x1b\\|\x07)|\x1b[()][A-Z0-9]|\x1b[^\[\]PX^_()]|[\x00-\x1a\x1c-\x1f]|[^\x00-\x1f\x1b]+',re.S)
    def __init__(s): s.g=[[' ']*W for _ in range(H)]; s.x=s.y=0; s.buf=''; s.top,s.bot=0,H-1; s.last=' '; s.sv=(0,0); s.unk={}
    def feed(s,t):
        t=s.buf+t; s.buf=''; i=0
        while i<len(t):
            m=s.P.match(t,i)
            if not m: s.buf=t[i:]; return
            k=m.group(0)
            if k[0]=='\x1b' and m.end()==len(t) and len(k)==1: s.buf=t[i:]; return
            i=m.end(); c=k[0]
            if c>=' ' and c!='\x1b': s.put(k)
            elif c=='\r': s.x=0
            elif c=='\n': s.nl()
            elif c=='\b': s.x=max(0,s.x-1)
            elif c=='\x1b' and len(k)>1 and k[1]=='[': s.csi(m.group(1),m.group(2),m.group(3),m.group(4))
            elif k=='\x1b7': s.sv=(s.x,s.y)
            elif k=='\x1b8': s.x,s.y=s.sv
            elif k=='\x1bM':
                if s.y==s.top: s.sc(-1)
                else: s.y-=1
    def nl(s):
        if s.y==s.bot: s.sc(1)
        elif s.y<H-1: s.y+=1
    def sc(s,n):
        for _ in range(abs(n)):
            if n>0: del s.g[s.top]; s.g.insert(s.bot,[' ']*W)
            else: del s.g[s.bot]; s.g.insert(s.top,[' ']*W)
    def put(s,k):
        for ch in k:
            if s.x>=W: s.x=0; s.nl()
            s.g[s.y][s.x]=ch; s.x+=1; s.last=ch
    def csi(s,p,a,i,f):
        if p or i: return
        v=[int(q or 0) for q in a.replace(':',';').split(';')] if a else []
        n=(v[0] if v and v[0] else 1)
        if f in 'Hf': s.y=min(H,(v[0] if v and v[0] else 1))-1; s.x=min(W,(v[1] if len(v)>1 and v[1] else 1))-1
        elif f=='A': s.y=max(0,s.y-n)
        elif f=='B': s.y=min(H-1,s.y+n)
        elif f=='C': s.x=min(W-1,s.x+n)
        elif f=='D': s.x=max(0,min(s.x,W-1)-n)
        elif f=='G': s.x=n-1
        elif f=='d': s.y=n-1
        elif f=='K':
            m=v[0] if v else 0; r=range(s.x,W) if m==0 else range(0,min(s.x+1,W)) if m==1 else range(W)
            for q in r: s.g[s.y][q]=' '
        elif f=='J':
            m=v[0] if v else 0
            if m==2: s.g=[[' ']*W for _ in range(H)]
            elif m==0:
                s.csi('','0','','K')
                for q in range(s.y+1,H): s.g[q]=[' ']*W
        elif f=='X':
            for q in range(s.x,min(W,s.x+n)): s.g[s.y][q]=' '
        elif f=='P': r=s.g[s.y]; del r[s.x:s.x+n]; r+= [' ']*(W-len(r))
        elif f=='@': r=s.g[s.y]; r[s.x:s.x]=[' ']*n; del r[W:]
        elif f=='b': s.put(s.last*n)
        elif f=='r': s.top=(v[0] if v and v[0] else 1)-1; s.bot=(v[1] if len(v)>1 and v[1] else H)-1; s.x=s.y=0
        elif f=='S': s.sc(n)
        elif f=='T': s.sc(-n)
        elif f=='L':
            for _ in range(n): del s.g[s.bot]; s.g.insert(s.y,[' ']*W)
        elif f=='M':
            for _ in range(n): del s.g[s.y]; s.g.insert(s.bot,[' ']*W)
        elif f not in 'mhlnqtcu': s.unk[f]=s.unk.get(f,0)+1
    def rows(s): return [''.join(r) for r in s.g]
class Bench:
    def __init__(b):
        b.d=tempfile.mkdtemp(prefix='hb',dir='/tmp'); d=b.d
        for q in ['home/.config/tmux','home/.local/state','rt','bin','home/proj','tmp']: os.makedirs(f'{d}/{q}',mode=0o700)
        for p in ['tmux-agent','tmux-revive','tmux-warp']:
            subprocess.run(['go','build','-trimpath','-ldflags','-s -w','-o',f'{d}/bin/{p}',f'./{p}'],cwd=ROOT,check=True,env=dict(os.environ,CGO_ENABLED='0'))
        shutil.copy(f'{ROOT}/tmux-warp/tmux-warp.sh',f'{d}/bin/tmux-warp.sh'); shutil.copy(f'{HERE}/agy',f'{d}/bin/agy')
        for p in ['notify-send','swaymsg','systemctl','systemd-inhibit','busctl','loginctl','jobgate','wl-copy']:
            with open(f'{d}/bin/{p}','w') as f: f.write('#!/bin/sh\nexit 0\n')
            os.chmod(f'{d}/bin/{p}',0o755)
        subprocess.run(['git','init','-q','-b','main',f'{d}/home/proj'],check=True)
        subprocess.run(['git','-C',f'{d}/home/proj','-c','user.name=a','-c','user.email=a@b','commit','-q','--allow-empty','-m','x'],check=True)
        now=time.strftime('%Y-%m-%dT%H:%M:%S.000Z',time.gmtime())
        with open(f'{d}/transcript.jsonl','w') as f:
            pad='lorem ipsum dolor '*150
            for i in range(600):
                f.write(json.dumps({'step_index':2*i,'source':'USER_EXPLICIT','type':'USER_INPUT','status':'DONE','created_at':now,'content':'<USER_REQUEST>\ngo\n</USER_REQUEST> '+pad})+'\n')
                f.write(json.dumps({'step_index':2*i+1,'source':'MODEL','type':'PLANNER_RESPONSE','status':'DONE','created_at':now,'content':pad+'done.','model':'gemini-4-neon-high','input_tokens':1000,'cache_read_tokens':90000,'output_tokens':300})+'\n')
        conf=open(f'{DATA}/tmux.conf').read()
        conf=re.sub(r'(?s)# --- TPM .*?\n(?=# Last, after tpm)','',conf)
        conf=re.sub(r'(?m)^(set-hook -g session-closed\[0\]|set-hook -g pane-set-clipboard|bind.*OV_|%hidden OV_|set -g @agent_repo_root|set -g @revive_scrollback_interval).*$','',conf)
        conf=conf.replace('~/.config/tmux/palette.conf',f'{DATA}/palette.conf').replace('~/.local/bin/tmux-warp.sh',f'{d}/bin/tmux-warp.sh')
        conf+=f'\nset -g @revive_scrollback_interval 0\nset -g @revive_ready 1\n'
        open(f'{d}/home/.config/tmux/tmux.conf','w').write(conf)
        open(f'{d}/home/.zshrc','w').write('PROMPT="%% "\n')
        b.env={'HOME':f'{d}/home','XDG_CONFIG_HOME':f'{d}/home/.config','XDG_STATE_HOME':f'{d}/home/.local/state','XDG_RUNTIME_DIR':f'{d}/rt','TMUX_TMPDIR':f'{d}/rt','TMPDIR':f'{d}/tmp','PATH':f'{d}/bin:/usr/bin:/bin','SHELL':'/usr/bin/zsh','TERM':'xterm-256color','LANG':'C.UTF-8','LC_ALL':'C.UTF-8','BENCH':d,'USER':'bench'}
        shutil.copytree(f'{DATA}/state',f'{d}/home/.local/state/tmux-agent')
        b.sock=f'{d}/rt/s'
        r=subprocess.run(['/usr/bin/tmux','-S',b.sock,'-f',f'{d}/home/.config/tmux/tmux.conf','new-session','-d','-s','main','-n','sh1','-x',str(W),'-y',str(H),'-c',f'{d}/home/proj'],env=b.env,capture_output=True,text=True)
        if r.returncode: raise SystemExit(r.stderr)
        b.tenv=dict(b.env); b.tenv['TMUX']=f'{b.sock},{b.t("display","-p","#{pid}")},0'
        b.panes={}
        for i in range(N):
            n=f'w{i+1:02d}'
            r=subprocess.run([f'{d}/bin/tmux-agent','start','--session','main','--name',n,'--cwd',f'{d}/home/proj','--timeout','20s','agy'],env=b.tenv,capture_output=True,text=True)
            if r.returncode: raise SystemExit(f'start {n}: {r.returncode} {r.stderr}')
            b.panes[n]=r.stdout.strip()
        b.t('new-window','-d','-n','sh2')
        b.idx={}
        for l in b.t('list-windows','-t','main','-F','#{window_name} #{window_index}').splitlines(): k,v=l.split(); b.idx[k]=v
        b.scr=Screen(); b.att()
        for n in list(b.panes): b.wait(lambda:os.path.exists(f'{d}/ready.{b.panes[n]}'),20,'ready')
    def t(b,*a):
        r=subprocess.run(['/usr/bin/tmux','-S',b.sock,*a],env=b.env,capture_output=True,text=True)
        return r.stdout.strip()
    def att(b):
        b.pid,b.fd=pty.fork()
        if b.pid==0:
            os.execve('/usr/bin/tmux',['tmux','-S',b.sock,'attach','-t','main'],b.env)
        fcntl.ioctl(b.fd,termios.TIOCSWINSZ,struct.pack('HHHH',H,W,0,0)); os.kill(b.pid,signal.SIGWINCH)
        b.dec=codecs.getincrementaldecoder('utf8')('replace')
        b.pump(1.5); b.key('\x1b[I')
    def pump1(b,to):
        r,_,_=select.select([b.fd],[],[],to)
        if r:
            data=os.read(b.fd,262144); t=time.perf_counter(); b.scr.feed(b.dec.decode(data)); return t
    def pump(b,s):
        e=time.perf_counter()+s
        while (l:=e-time.perf_counter())>0: b.pump1(l)
    def wait(b,cond,to,what):
        """Time at which cond first held on screen."""
        t0=time.perf_counter()
        if cond(): return t0
        while time.perf_counter()-t0<to:
            t=b.pump1(0.02)
            if cond(): return t or time.perf_counter()
        print('\n'.join(r[:120] for r in b.scr.rows()),file=sys.stderr); raise TimeoutError(what)
    def settle(b,quiet=0.35,mx=4):
        e=time.perf_counter()+mx; last=time.perf_counter()
        while time.perf_counter()<e and time.perf_counter()-last<quiet:
            if b.pump1(0.05): last=time.perf_counter()
    def key(b,s): os.write(b.fd,s.encode()); return time.perf_counter()
    def hook(b,n,ev,extra=''):
        with open(f'{b.d}/fifo.{b.panes[n]}','w') as f:
            t=time.perf_counter(); f.write(f'{ev}\t{extra}\n')
        return t
    # what the screen shows
    def bar(b,n):
        m=re.search(r'(\S?) ?'+b.idx[n]+':'+n+' ',b.scr.rows()[0]); return m.group(1) if m else None
    def panel(b,n):
        for r in b.scr.rows()[1:]:
            if re.search(r'\b'+n+r'\b',r[:40]): return r[:40]
        return None
    def cur(b): return b.t('display','-p','-t','main:','#{window_name}')
    def body(b,n):
        want='BODY'+b.panes[n]; return any(re.search(re.escape(want)+r'(?!\d)',r) for r in b.scr.rows()[1:8])
    def close(b):
        try: os.kill(b.pid,signal.SIGKILL); os.waitpid(b.pid,0)
        except Exception: pass
        mark=('BENCH='+b.d).encode()
        for _ in range(40):
            left=[]
            for p in os.listdir('/proc'):
                if p.isdigit():
                    try:
                        if mark in open(f'/proc/{p}/environ','rb').read().split(b'\0'): left.append(int(p))
                    except OSError: pass
            if not left: break
            for p in left:
                try: os.kill(p,signal.SIGKILL)
                except OSError: pass
            time.sleep(.05)
        shutil.rmtree(b.d,ignore_errors=True)
    def opened(b,n):
        """The panel's row of window n is the open one, under the cursor."""
        rows=b.scr.rows()
        for i,r in enumerate(rows[1:-2],1):
            if re.search(r'\b'+n+r'\b',r[:40]): return r[0]=='▌' and 'in context' in rows[i+2][:40]
        return False
    def panel_open(b,focus=False):
        b.key('\x00f'); b.wait(lambda:b.panel('w05'),8,'panel')
        b.pump(1)
        if not focus: b.t('select-pane','-t','main:.2'); b.pump(.5)
R={}
def rec(k,t0,t): R.setdefault(k,[]).append((t-t0)*1000)
def med(k): return S.median(R[k])
def until(b,t0,conds,what):
    """Records when each condition first held."""
    got={}; dl=time.perf_counter()+6
    while len(got)<len(conds):
        t=b.pump1(.05) or time.perf_counter()
        for k,c in conds.items():
            if k not in got and c(): got[k]=t; rec(k,t0,t)
        if t>dl:
            print('\n'.join(r[:120] for r in b.scr.rows()),file=sys.stderr); raise TimeoutError(f'{what}: {set(conds)-set(got)}')
SHOWN,OPEN=': window shown',': window shown and row open'
def nav(b,reps):
    b.panel_open(True); b.key('\x002'); b.pump(1)
    def move(k,n,t0): until(b,t0,{k+SHOWN:lambda:b.body(n),k+OPEN:lambda:b.body(n) and b.opened(n)},n)
    for i in range(reps): b.settle(); move('panel ↓',f'w{i+2:02d}',b.key('\x1b[B'))
    # A key held: eight moves at a keyboard's repeat, to the last one's end.
    at=reps+1
    for i in range(6):
        up=i%2==1; at+=-8 if up else 8; b.settle()
        for _ in range(8): t0=b.key('\x1b[A' if up else '\x1b[B'); _ == 7 or b.pump(.033)
        move('panel key held, last move',f'w{at:02d}',t0)
    b.key('\x001'); b.pump(.5); b.t('select-pane','-t','main:.2'); b.pump(.5)
    for i in range(reps): b.settle(); move('prefix n',f'w{i+1:02d}',b.key('\x00n'))
    return med('panel ↓'+OPEN)+med('panel key held, last move'+OPEN)+med('prefix n'+OPEN)
P,Q=',"invocationNum":0,"lastUserInput":"go"',',"toolCall":{"name":"ask_question","args":{}}'
E=',"terminationReason":"STOP","fullyIdle":true'
def icons(b,reps):
    b.panel_open()
    def step(n,what,ev,x,g):
        b.settle(); t0=b.hook(n,ev,x)
        until(b,t0,{what+', bar':lambda:b.bar(n)==g,what+', panel':lambda:g in (b.panel(n) or '')[:6]},n)
    for i in range(reps):
        n=f'w{i%8+1:02d}'
        step(n,'prompt sent ●','PreInvocation',P,'●'); step(n,'needs you ?','PreToolUse',Q,'?')
        step(n,'answered ●','PostToolUse',Q,'●'); step(n,'turn ends ✓','Stop',E,'✓')
        b.settle(); t0=b.key('\x00'+b.idx[n]); g='done window opened, ✓ gone, '
        until(b,t0,{g+'bar':lambda:b.body(n) and b.bar(n) in ('',' '),g+'panel':lambda:b.body(n) and '✓' not in (b.panel(n) or '✓')[:6]},n)
        b.key('\x001'); b.pump(.3)
    return sum(med(k) for k in R if k.endswith('panel'))
def burst(b,reps):
    ns=[f'w{j:02d}' for j in range(1,9)]
    for i in range(reps):
        for ev,x,g in (('PreInvocation',P,'●'),('Stop',E,'✓')):
            b.settle(); t0=time.perf_counter()
            for n in ns: b.hook(n,ev,x)
            until(b,t0,{f'8 at once, last {g}, bar':lambda:all(b.bar(n)==g for n in ns),f'8 at once, last {g}, panel':lambda:all(g in (b.panel(n) or '')[:6] for n in ns)},'burst')
    return med('8 at once, last ●, panel')+med('8 at once, last ✓, panel')
def open_(b,reps):
    for i in range(reps):
        b.settle(); until(b,b.key('\x00f'),{'panel opens':lambda:'w05' in (b.panel('w05') or '')},'open')
        b.pump(.5); b.key('\x00f'); b.wait(lambda:b.panel('w05') is None,6,'close')
    return med('panel opens')
def jump(b,reps):
    for i in range(reps):
        n=f'w{i%8+1:02d}'; b.hook(n,'PreInvocation',P); b.wait(lambda:b.bar(n)=='●',5,'●'); b.settle(); b.hook(n,'Stop',E); b.wait(lambda:b.bar(n)=='✓',5,'✓')
        b.settle(); until(b,b.key('\x00o'),{'jump: window shown':lambda:b.body(n)},'jump'); b.pump(.4); b.key('\x001'); b.pump(.2)
    return med('jump: window shown')
def dash(b,reps):
    for i in range(reps):
        b.settle(); until(b,b.key('\x00a'),{'dashboard: numbers shown':lambda:len(re.findall(r'\d+%','\n'.join(b.scr.rows())))>=4},'dash'); b.pump(.5); b.key('q'); b.pump(.6)
    return med('dashboard: numbers shown')
def resume(reps):
    """The resume list of the real transcripts, read only, without its popup."""
    with tempfile.TemporaryDirectory() as d:
        subprocess.run(['go','build','-trimpath','-ldflags','-s -w','-o',d+'/tmux-agent','./tmux-agent'],cwd=ROOT,check=True,env=dict(os.environ,CGO_ENABLED='0'))
        env={k:v for k,v in os.environ.items() if k not in ('TMUX','TMUX_PANE')}
        for i in range(reps):
            t0=time.perf_counter(); r=subprocess.run([d+'/tmux-agent','resume','--json'],env=env,capture_output=True); t=time.perf_counter()
            if r.returncode or len(r.stdout)<1000: raise SystemExit(f'resume: {r.returncode} {r.stderr}')
            rec('resume list read',t0,t)
    return med('resume list read')
def rest(b):
    m=open_(b,5)+jump(b,5)+dash(b,5)+resume(5)
    b.panel_open()
    return m+burst(b,4)
PARTS={'nav':lambda b:nav(b,8),'icons':lambda b:icons(b,6),'rest':rest}
def main():
    part=sys.argv[1]; b=Bench()
    try: b.settle(); m=PARTS[part](b)
    finally: b.close()
    rev=subprocess.run(['git','-C',ROOT,'rev-parse','--short','HEAD'],capture_output=True,text=True).stdout.strip()
    for k,v in R.items():
        v=sorted(v); print(f'{k:50} n {len(v):2}  median {S.median(v):6.1f}  p90 {v[min(len(v)-1,int(len(v)*.9))]:6.1f}  worst {v[-1]:6.1f}')
        if o:=os.environ.get('BENCH_OUT'):
            with open(o,'a') as f: f.write(json.dumps({'tree':ROOT,'rev':rev,'part':part,'action':k,'ms':v})+'\n')
    print(f'{m:.1f}')
main()
