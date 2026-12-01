# Controlla (con podman e la rete) che ogni nome del catalogo esista nei repository di base di ogni release supportata.
# Uso: python3 internal/pkgcatalog/verify_availability.py  -- non gira nei test automatici (serve la rete).
import json,subprocess,sys,concurrent.futures as cf
import os,sys
cat=json.load(open(os.path.join(os.path.dirname(os.path.abspath(__file__)),"catalog.json")))
IMG={"debian-12":("apt","docker.io/library/debian:12"),"debian-13":("apt","docker.io/library/debian:13"),
 "ubuntu-22.04":("apt","docker.io/library/ubuntu:22.04"),"ubuntu-24.04":("apt","docker.io/library/ubuntu:24.04"),"ubuntu-26.04":("apt","docker.io/library/ubuntu:26.04"),
 "rocky-8":("dnf","docker.io/library/rockylinux:8"),"rocky-9":("dnf","docker.io/library/rockylinux:9"),"rocky-10":("dnf","docker.io/rockylinux/rockylinux:10")}
def run(os_):
    fam,img=IMG[os_]
    names=sorted({n for p in cat["packages"] if os_ not in p.get("not_on",[]) for n in p.get("os",{}).get(os_,{}).get(fam,p.get(fam,[]))})
    if fam=="apt":
        script='export DEBIAN_FRONTEND=noninteractive; apt-get update -qq >/dev/null 2>&1; for n in "$@"; do c=$(apt-cache policy "$n" 2>/dev/null | sed -n "s/^ *Candidate: //p"); [ -n "$c" ] && [ "$c" != "(none)" ] || echo "MISSING $n"; done'
    else:
        script='sed -i "s|^mirrorlist=|#mirrorlist=|; s|^#baseurl=http://dl.rockylinux.org/\\$contentdir|baseurl=https://dl.rockylinux.org/pub/rocky|" /etc/yum.repos.d/*.repo 2>/dev/null; dnf -q makecache >/dev/null 2>&1; for n in "$@"; do dnf -q repoquery --available "$n" 2>/dev/null | grep -q . || dnf -q repoquery --whatprovides "$n" 2>/dev/null | grep -q . || echo "MISSING $n"; done'
    r=subprocess.run(["podman","run","--rm","--network=host",img,"bash","-c",script,"x"]+names,capture_output=True,text=True,timeout=900)
    return os_,[l.split()[1] for l in r.stdout.splitlines() if l.startswith("MISSING")],r.returncode,r.stderr[-200:]
with cf.ThreadPoolExecutor(4) as ex:
    res=list(ex.map(run,IMG))
out={}
for os_,miss,rc,err in res:
    print(os_,"rc",rc,"mancanti:",miss, err if rc else "")
    out[os_]=miss
json.dump(out,open("/dev/null","w"))
