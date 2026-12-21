// ============================================================
// 虚拟网总控台 · 免费信令/中继 (Cloudflare Workers + Durable Objects)
// - /ws        controlnet 信令：注册、节点列表、offer/answer/candidate、relay
// - /vnet/ws   vnet 中继：L2 以太网帧 + L3 IP 包 + ARP 代答 + 桥接
// 免费层：10 万请求/天，DNS 常驻，不用信用卡。token 走环境变量。
// ============================================================

const DEFAULT_TOKEN = "REPLACE_ME_BEFORE_DEPLOY"; // 部署前改成你自己的 token，或用环境变量 VNET_TOKEN 覆盖
const GW_MAC = [0x02, 0x00, 0x00, 0x00, 0x00, 0x01];
const FF_MAC = [0xff, 0xff, 0xff, 0xff, 0xff, 0xff];
const ETH_IPV4 = 0x0800, ETH_ARP = 0x0806;

function json(obj){ return JSON.stringify(obj); }
function hex(bytes){ return Array.from(new Uint8Array(bytes)).map(b=>b.toString(16).padStart(2,"0")).join(""); }
function randomId(){ return hex(crypto.getRandomValues(new Uint8Array(8))); }
function macStr(b){ return Array.from(b).slice(0,6).map(x=>x.toString(16).padStart(2,"0")).join(":"); }
function ipStr(b){ return Array.from(b.slice(0,4)).join("."); }
function u16(b,o){ return (b[o]<<8)|b[o+1]; }
function setU16(b,o,v){ b[o]=(v>>8)&255; b[o+1]=v&255; }
function isBroadcast(m){ return m.length>=6 && Array.from(m.slice(0,6)).every(x=>x===255); }
function isMulticast(m){ return m.length>0 && (m[0]&1)===1; }

// ---------- controlnet 信令 Durable Object ----------
export class SignalRoom {
  constructor(state){ this.state=state; }

  async fetch(request){
    if(request.headers.get("Upgrade")!=="websocket") return new Response("signal alive",{status:200});
    const pair=new WebSocketPair(); const [client,server]=Object.values(pair);
    this.state.acceptWebSocket(server);
    server.serializeAttachment({id:randomId(),name:"",role:"",os:"",mode:"",ip:"",mac:""});
    return new Response(null,{status:101,webSocket:client});
  }

  peers(){ return this.state.getWebSockets().map(ws=>ws.deserializeAttachment()).filter(p=>p&&p.name); }

  send(ws,m){ try{ ws.send(json(m)); }catch(e){} }
  broadcastPeers(){
    const peers=this.peers();
    this.state.getWebSockets().forEach(ws=>this.send(ws,{t:"peers",peers}));
  }
  find(id){ return this.state.getWebSockets().find(ws=>{ const p=ws.deserializeAttachment(); return p&&p.id===id; }); }

  async webSocketMessage(ws, message){
    let m; try{ m=JSON.parse(message); }catch(e){ return; }
    const p=ws.deserializeAttachment()||{};
    switch(m.t){
      case "hello":
        Object.assign(p,{name:m.name||"",role:m.role||"",os:m.os||"",mode:m.mode||"",ip:m.ip||"",mac:m.mac||""});
        ws.serializeAttachment(p);
        this.send(ws,{t:"welcome",id:p.id,peers:this.peers()});
        this.broadcastPeers();
        break;
      case "offer": case "answer": case "candidate": case "relay": {
        if(!m.to) break;
        const target=this.find(m.to);
        if(target) this.send(target,{t:m.t,from:p.id,to:m.to,data:m.data});
        else this.send(ws,{t:"error",msg:"peer not found: "+m.to});
        break;
      }
      case "ping": this.send(ws,{t:"pong"}); break;
    }
  }

  async webSocketClose(ws){
    const p=ws.deserializeAttachment()||{};
    this.state.getWebSockets().forEach(other=>{ if(other!==ws) this.send(other,{t:"bye",from:p.id}); });
    this.broadcastPeers();
  }
  async webSocketError(ws){ await this.webSocketClose(ws); }
}

// ---------- vnet 中继 Durable Object ----------
export class VnetRoom {
  constructor(state){ this.state=state; }

  async fetch(request){
    if(request.headers.get("Upgrade")!=="websocket") return new Response("vnet relay alive",{status:200});
    const url=new URL(request.url);
    const mode=url.searchParams.get("mode");
    const ipRaw=url.searchParams.get("ip")||"";
    const macRaw=url.searchParams.get("mac")||"";
    const ip=ipRaw.split(".").map(Number);
    if((mode!=="l2"&&mode!=="l3")||ip.length!==4||ip.some(x=>isNaN(x)||x<0||x>255)){
      return new Response("bad mode/ip",{status:400});
    }
    if(mode==="l2"&&macRaw.split(":").length!==6) return new Response("bad mac",{status:400});

    const pair=new WebSocketPair(); const [client,server]=Object.values(pair);
    this.state.acceptWebSocket(server);
    server.serializeAttachment({
      id:randomId(), mode, ip:new Uint8Array(ip),
      mac:mode==="l2"?new Uint8Array(macRaw.split(":").map(x=>parseInt(x,16))):null,
      name:url.searchParams.get("name")||"", kicked:false
    });
    server.send(json({t:"welcome",ok:true,id:server.deserializeAttachment().id,ip:ipRaw,mode,
      gwIP:"10.66.0.1",gwMAC:GW_MAC.map(x=>x.toString(16).padStart(2,"0")).join(":"),
      peers:this.state.getWebSockets().length}));
    return new Response(null,{status:101,webSocket:client});
  }

  clients(){ return this.state.getWebSockets().map(ws=>[ws,ws.deserializeAttachment()]).filter(([ws,p])=>p&&!p.kicked); }
  byIP(ip){ const key=Array.from(ip).join("."); return this.clients().find(([ws,p])=>Array.from(p.ip).join(".")===key); }
  byMAC(mac){ const key=macStr(mac); return this.clients().find(([ws,p])=>p.mode==="l2"&&p.mac&&macStr(p.mac)===key); }
  target(ws){ return ws; }
  send(ws,bytes){ try{ ws.send(bytes); }catch(e){} }
  floodL2(from,frame){ this.clients().forEach(([ws,p])=>{ if(p.mode==="l2"&&ws!==from) this.send(ws,frame); }); }
  floodL3(from,packet){ this.clients().forEach(([ws,p])=>{ if(p.mode==="l3"&&ws!==from) this.send(ws,packet); }); }

  forwardByMAC(from,dst,frame){
    if(isBroadcast(dst)||isMulticast(dst)){ this.floodL2(from,frame); return; }
    const hit=this.byMAC(dst);
    if(hit&&hit[0]!==from) this.send(hit[0],frame); else this.floodL2(from,frame);
  }

  arpReply(from,frame){
    if(frame.length<42) return;
    const arp=frame.subarray(14);
    if(u16(arp,6)!==1) return;
    const reqSHA=arp.subarray(8,14), reqSPA=arp.subarray(14,18), targetIP=arp.subarray(24,28);
    const hit=this.byIP(targetIP);
    if(!hit){ this.floodL2(from,frame); return; }
    let replyMAC=hit[1].mode==="l2"?hit[1].mac:GW_MAC;
    const b=new Uint8Array(42);
    b.set(reqSHA,0); b.set(replyMAC,6); setU16(b,12,ETH_ARP);
    const a=b.subarray(14);
    setU16(a,0,1); setU16(a,2,ETH_IPV4); a[4]=6; a[5]=4; setU16(a,6,2);
    a.set(replyMAC,8); a.set(targetIP,14); a.set(reqSHA,18); a.set(reqSPA,24);
    this.send(from,b);
  }

  ethFrame(dst,src,type,payload){
    const b=new Uint8Array(14+payload.length);
    b.set(dst,0); b.set(src,6); setU16(b,12,type); b.set(payload,14);
    return b;
  }

  handleL2(from,frame){
    if(frame.length<14) return;
    const src=frame.subarray(6,12), dst=frame.subarray(0,6), type=u16(frame,12);
    const p=from.deserializeAttachment();
    if(p.mode==="l2"){ p.mac=new Uint8Array(src); from.serializeAttachment(p); }
    if(type===ETH_ARP){ if(frame.length>=42&&u16(frame,20)===1){ this.arpReply(from,frame); return; } this.forwardByMAC(from,dst,frame); return; }
    if(type===ETH_IPV4&&frame.length>=34){
      const dstIP=frame.subarray(30,34), s=ipStr(dstIP);
      if(s==="255.255.255.255"||s.endsWith(".255")){ this.floodL2(from,frame); this.floodL3(null,frame.subarray(14)); return; }
      const hit=this.byIP(dstIP);
      if(hit){ if(hit[1].mode==="l2") this.send(hit[0],frame); else this.send(hit[0],frame.subarray(14)); return; }
      this.floodL2(from,frame); return;
    }
    this.forwardByMAC(from,dst,frame);
  }

  handleL3(from,packet){
    if(packet.length<20) return;
    const dstIP=packet.subarray(16,20), s=ipStr(dstIP);
    if(s==="255.255.255.255"||s.endsWith(".255")){
      this.floodL3(from,packet);
      const eth=this.ethFrame(FF_MAC,GW_MAC,ETH_IPV4,packet);
      this.clients().forEach(([ws,p])=>{ if(p.mode==="l2") this.send(ws,eth); });
      return;
    }
    const hit=this.byIP(dstIP);
    if(hit){ if(hit[1].mode==="l3") this.send(hit[0],packet); else this.send(hit[0],this.ethFrame(hit[1].mac,GW_MAC,ETH_IPV4,packet)); return; }
    this.floodL3(from,packet);
  }

  async webSocketMessage(ws,message){
    let bytes;
    if(typeof message==="string"){ try{ const m=JSON.parse(message); if(m.t==="ping") ws.send(json({t:"pong"})); }catch(e){} return; }
    else if(message instanceof ArrayBuffer) bytes=new Uint8Array(message);
    else if(ArrayBuffer.isView(message)) bytes=new Uint8Array(message.buffer,message.byteOffset,message.byteLength);
    else return;
    const p=ws.deserializeAttachment();
    if(!p||p.kicked) return;
    if(p.mode==="l2") this.handleL2(ws,bytes); else this.handleL3(ws,bytes);
  }

  async webSocketClose(ws){
    const p=ws.deserializeAttachment();
    if(p) p.kicked=true;
    if(ws.deserializeAttachment) ws.serializeAttachment(p);
  }
  async webSocketError(ws){ await this.webSocketClose(ws); }
}

// ---------- Worker 路由 ----------
export default {
  async fetch(request,env){
    const url=new URL(request.url);
    const token=url.searchParams.get("token")||"";
    const want=(env.VNET_TOKEN||DEFAULT_TOKEN);
    if(token!==want) return new Response("forbidden",{status:403});

    if(url.pathname==="/ws"){
      const id=env.SIGNAL.idFromName("main");
      return env.SIGNAL.get(id).fetch(request);
    }
    if(url.pathname==="/vnet/ws"){
      const id=env.VNET.idFromName("main");
      return env.VNET.get(id).fetch(request);
    }
    return new Response("虚拟网免费服务器 alive\ncontrolnet: /ws\nvnet: /vnet/ws",{status:200,headers:{"content-type":"text/plain; charset=utf-8"}});
  }
};
