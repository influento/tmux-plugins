# reqs.py TRANSCRIPT: per API request, the attachments before it and what its new blobs carry
import json,sys
blobs={}; att=[]; n=0
words=("deferred tools are now available","SendMessage","skills are available","# Environment","KESTREL")
for l in open(sys.argv[1]):
    o=json.loads(l); t=o.get("type")
    if t=="api-request-blob": blobs[o["hash"]]=json.dumps(o["message"])
    elif t=="attachment": att.append(o["attachment"].get("type"))
    elif t=="user" and isinstance(o.get("message",{}).get("content"),str): att.append("user:"+o["message"]["content"][:40])
    elif t=="api-request":
        txt=" ".join(blobs.get(h,"") for h in r.get("tail",[])) if (r:=o) else ""
        print(f"req{n} {o['thread']['type']} att={att}\n     ", {w:(w in txt) for w in words}); att=[]; n+=1
