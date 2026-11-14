import { test, expect, type Page } from "@playwright/test";
import { readFile } from "node:fs/promises";

test("GPU stream controls and real fragmented H264 playback", async ({ page }) => {
  test.setTimeout(110000);
  const live=process.env.AGENTTREE_VIDEO_LIVE_READY ? JSON.parse(await readFile(process.env.AGENTTREE_VIDEO_LIVE_READY,"utf8")) as {url:string;token:string} : undefined;
  const direct=Boolean(live&&!process.env.AGENTTREE_VIDEO_MSE);
  test.skip(!process.env.AGENTTREE_VIDEO_SAMPLE&&!live, "opt-in GPU/browser video check");
  const sample = live ? Buffer.alloc(0) : await readFile(process.env.AGENTTREE_VIDEO_SAMPLE!);
  const parts: Buffer[] = [];
  for (let offset=0;offset<sample.length;) {
    const size=sample.readUInt32BE(offset);
    if(size<8 || offset+size>sample.length)throw new Error("invalid test MP4");
    parts.push(sample.subarray(offset,offset+size));offset+=size;
  }
  await setupVideoScreen(page);
  let requested="";
  let timer:ReturnType<typeof setInterval>|undefined;
  if(!live)await page.routeWebSocket("**/screen/video/ws?*",(ws)=>{
    requested=ws.url();
    ws.send(JSON.stringify({type:"video",version:1,mime:'video/mp4; codecs="avc1.4D4034"',width:3840,height:2160,sourceWidth:3840,sourceHeight:2160,fps:60}));
    const queue=[...parts];
    timer=setInterval(()=>{
      if(!queue.length){clearInterval(timer);return}
      const batch:Buffer[]=[];let frames=0;
      while(queue.length&&frames<6){const part=queue.shift()!;batch.push(part);if(part.toString("ascii",4,8)==="mdat")frames++;}
      ws.send(Buffer.concat(batch));
    },100);
    ws.onClose(()=>clearInterval(timer));
  });
  try {
    if(live)await page.context().addCookies([{name:"agenttree_token",value:live.token,url:live.url}]);
    await page.goto(live?.url||"/");
    if(!direct)await page.getByRole("checkbox",{name:"Low latency",exact:true}).uncheck();
    await page.getByRole("spinbutton",{name:"Stream width"}).fill("3840");
    await page.getByRole("spinbutton",{name:"Stream height"}).fill("2160");
    await page.getByRole("spinbutton",{name:"FPS",exact:true}).fill("61");
    await page.getByRole("button",{name:"Apply GPU video"}).click();
    expect(requested).toBe("");
    await page.getByRole("spinbutton",{name:"FPS",exact:true}).fill("60");
    await page.getByRole("button",{name:"Apply GPU video"}).click();
    if(!live)await expect.poll(()=>requested).toContain("width=3840&height=2160&fps=60");
    if(direct){
      await expect.poll(()=>page.locator("canvas").evaluate((v)=>(v as HTMLCanvasElement).width)).toBe(3840);
      await expect.poll(()=>page.locator("canvas").evaluate((v)=>Number((v as HTMLCanvasElement).dataset.frames||0)),{timeout:10000}).toBeGreaterThan(60);
    }else{
      await expect.poll(()=>page.locator("video").evaluate((v)=>(v as HTMLVideoElement).videoWidth)).toBe(3840);
      await expect.poll(()=>page.locator("video").evaluate((v)=>(v as HTMLVideoElement).getVideoPlaybackQuality().totalVideoFrames),{timeout:10000}).toBeGreaterThan(60);
    }
    await expect(page.locator(".screen-video-stats")).toContainText(direct?"drawn fps":"presented fps");
    console.log("Synthetic GPU playback:",await page.locator(".screen-video-stats").innerText());
    await expect.poll(async()=>{
      const stats=await page.locator(".screen-video-stats").innerText();
      return Number(stats.match(/([\d.]+) (?:presented|drawn) fps/)?.[1]||0);
    },{timeout:10000}).toBeGreaterThanOrEqual(live?59:55);
    console.log("Steady GPU playback:",await page.locator(".screen-video-stats").innerText());
    if(direct)await expect.poll(()=>page.locator("canvas").evaluate((v)=>Number((v as HTMLCanvasElement).dataset.queueMs)),{timeout:5000}).toBeLessThan(50);
    if(live&&direct&&process.env.AGENTTREE_VIDEO_SUSTAINED==="1"){
      const sample=()=>page.locator("canvas").evaluate((el)=>({frames:Number((el as HTMLCanvasElement).dataset.frames),time:Number((el as HTMLCanvasElement).dataset.sampleAt)}));
      const before=await sample();
      for(let i=0;i<60;i++)await page.waitForTimeout(1000);
      const after=await sample(),fps=(after.frames-before.frames)*1000/(after.time-before.time);
      console.log("Live direct 60-second drawn fps:",fps.toFixed(2));
      console.log("Direct counters:",await page.locator("canvas").evaluate((el)=>({...((el as HTMLCanvasElement).dataset)})));
      expect(fps).toBeGreaterThanOrEqual(59);
      console.log("Direct final pipeline:",await page.locator(".screen-video-stats").innerText());
    }
    if(live&&!direct&&process.env.AGENTTREE_VIDEO_SUSTAINED==="1"){
      const before=await page.locator("video").evaluate((el)=>{const q=(el as HTMLVideoElement).getVideoPlaybackQuality();return {frames:q.totalVideoFrames-q.droppedVideoFrames,time:performance.now()}});
      for(let i=0;i<60;i++)await page.waitForTimeout(1000);
      const after=await page.locator("video").evaluate((el)=>{const q=(el as HTMLVideoElement).getVideoPlaybackQuality();return {frames:q.totalVideoFrames-q.droppedVideoFrames,time:performance.now()}});
      const fps=(after.frames-before.frames)*1000/(after.time-before.time);
      console.log("Live 60-second presented fps:",fps.toFixed(2));
      expect(fps).toBeGreaterThanOrEqual(59);
    }
    if(live){
      await page.getByRole("spinbutton",{name:"Stream width"}).fill("1920");
      await page.getByRole("spinbutton",{name:"Stream height"}).fill("1080");
      await page.getByRole("spinbutton",{name:"FPS",exact:true}).fill("30");
      await page.getByRole("button",{name:"Apply GPU video"}).click();
      await expect.poll(()=>page.locator(direct?"canvas":"video").evaluate((v)=>v instanceof HTMLCanvasElement?v.width:(v as HTMLVideoElement).videoWidth),{timeout:10000}).toBe(1920);
    }
    await page.getByRole("button",{name:"Use JPEG"}).click();
    await expect(page.locator("video")).toHaveCount(0);
  } finally {clearInterval(timer);if(live)await page.request.post(live.url+"/__video_test_done")}
});

async function setupVideoScreen(page: Page) {
  await page.addInitScript(()=>{
    Object.assign(window,{EventSource:class {
      listeners:Record<string,((e:{data:string})=>void)[]>={};onopen:(()=>void)|null=null;
      constructor(){setTimeout(()=>{
        this.onopen?.();
        const emit=(type:string,event:unknown)=>this.listeners[type]?.forEach((fn)=>fn({data:JSON.stringify(event)}));
        emit("machines",{type:"machines",data:[{id:"self",name:"Computer",os:"windows",state:"online",self:true,protocol:2}]});
        emit("snapshot",{type:"snapshot",machine:"self",data:{nodes:[
          {id:"computer",type:"computer",title:"Computer",fields:{},inputs:{},position:{x:0,y:0}},
          {id:"view",type:"screen-view",title:"Screen view",fields:{},inputs:{screen:[{machine:"self",node:"computer",port:"screen"}]},position:{x:340,y:0}}
        ],states:{computer:{outputs:{screen:{type:"screen",value:{machine:"self",supported:true,remoteDesktop:1}}},status:{state:"ok"}}}}});
      },0)}
      addEventListener(type:string,fn:(e:{data:string})=>void){(this.listeners[type]??=[]).push(fn)}close(){}
    }});
  });
  await page.route("**/api/v1/local/screen/settings",(route)=>route.fulfill({json:{allowScreenView:true,allowScreenControl:true,allowClipboard:true}}));
  await page.routeWebSocket("**/screen/stream/ws",()=>{});
  await page.routeWebSocket("**/screen/control/ws",(ws)=>ws.send(JSON.stringify({type:"hello",version:1,controlAllowed:true,clipboardAllowed:true})));
}

test("direct decoding renders Annex B, recovers after a burst, and releases canvas",async({page})=>{
  const samples=(JSON.parse(await readFile(new URL("../fixtures/black-avc.json",import.meta.url),"utf8")) as string[]).map((s)=>Buffer.from(s,"base64"));
  await setupVideoScreen(page);
  let timer:ReturnType<typeof setInterval>|undefined;
  let send:()=>void=()=>{};
  await page.routeWebSocket("**/screen/video/ws?*",(ws)=>{
    expect(ws.url()).toContain("format=annexb");
    ws.send(JSON.stringify({type:"video",version:2,format:"annexb",width:256,height:144,sourceWidth:256,sourceHeight:144,fps:30}));
    let n=0;
    send=()=>{const data=samples[n%samples.length];const packet=Buffer.alloc(data.length+9);packet[0]=1;packet.writeBigUInt64BE(BigInt(n++*33333),1);data.copy(packet,9);ws.send(packet)};
    timer=setInterval(send,33);ws.onClose(()=>clearInterval(timer));
  });
  try{
    await page.goto("/");
    await page.getByRole("spinbutton",{name:"Stream width"}).fill("256");
    await page.getByRole("spinbutton",{name:"Stream height"}).fill("144");
    await page.getByRole("spinbutton",{name:"FPS",exact:true}).fill("30");
    await page.getByRole("button",{name:"Apply GPU video"}).click();
    const canvas=page.locator("canvas");
    await expect.poll(()=>canvas.evaluate((v)=>(v as HTMLCanvasElement).width)).toBe(256);
    const before=await canvas.evaluate((v)=>Number((v as HTMLCanvasElement).dataset.frames||0));
    for(let i=0;i<20;i++)send();
    await expect.poll(()=>canvas.evaluate((v)=>Number((v as HTMLCanvasElement).dataset.frames||0)),{timeout:5000}).toBeGreaterThan(before);
    await expect(page.getByRole("alert")).toHaveCount(0);
    await page.getByRole("button",{name:"Use JPEG"}).click();
    await expect(canvas).toHaveCount(0);
  }finally{clearInterval(timer)}
});
