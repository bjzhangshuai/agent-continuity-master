(() => {
  const root = $("bot-root"), task = $("bot-task");
  let epoch = 0;
  const option = (name, value) => new Option(name, value);
  function field(parent, label, tag, value = "", id = "") {
    const wrap = el("label", label), item = document.createElement(tag);
    if (id) item.id=id;
    if (tag === "input" && typeof value === "boolean") { item.type = "checkbox"; item.checked = value; }
    else item.value = value;
    wrap.append(item); parent.append(wrap);
    return item;
  }
  const button = (title, run, cls = "") => {
    const b = financeButton(title,run);
    if(cls) b.className = cls;
    return b;
  };
  function card(target, title) {
    const box=el("section","","card"); box.append(el("h3",title));target.append(box);return box;
  }
  const list = str => str.split(/[,，]/).map(v => v.trim()).filter(Boolean);
  const base = () => "/v1/tasks/" + encodeURIComponent(task.value);
  async function load() {
    const id=task.value, active=++epoch;
    root.replaceChildren();
    try {
      const {tasks}=await api("/v1/tasks");
      if(active!==epoch)return;
      task.replaceChildren(...(tasks||[]).map(t => option(t.title+" · "+t.task_id.slice(-6),t.task_id)));
      if([...task.options].some(o => o.value===id))task.value=id;
      if(!task.value) {
        root.append(el("p",tr("在工作区创建第一个任务后，可在此配置机器人。","Create a task in the workspace to configure bots."),"card"));
        return;
      }
      await show();
    } catch(e){ if(active===epoch)toast(e.message); }
  }
  async function show(selected = "") {
    const active=++epoch, path=base();
    root.replaceChildren(el("p",tr("读取任务配置…","Loading task…"),"muted"));
    try{
      const [data,lib]=await Promise.all([api(path+"/bot-studio"),api(path+"/bot-knowledge")]);
      if(active!==epoch)return;
      const v=data.status, b=v.effective;
      const stats=el("div","","provider-grid");
      for(const [label,value] of [
        [tr("已发布机器人","Published bots"),data.slots+" / "+b.bot_slots],
        [tr("使用中的群","Group slots"),data.groups+" / "+b.group_slots],
        [tr("今日回复","Replies today"),v.daily_bot_replies_used+" / "+b.daily_bot_replies],
        ["Token",v.daily_tokens_used+" / "+b.daily_tokens],
        [tr("模型成本预算","Model budget"),"¥"+v.daily_cost_micros_used/1e6+" / ¥"+b.daily_cost_micros/1e6]
      ]){const c=el("article","","provider-card");c.append(el("span",label,"muted"),el("strong",value));stats.append(c);}
      const columns=el("div","","bot-columns"), side=el("section"), center=el("section"), tools=el("section");
      columns.append(side,center,tools);
      root.replaceChildren(stats,el("p",data.demo ? tr("演示模型仅回显输入和检索片段，不会向外发送。","Demo responses echo input and retrieval excerpts locally.") : tr("已连接正式模型。发送前请确认允许传输内容。","Live models. Confirm permission to transmit content before sending."),"payment-warning"),columns);
      const menu=card(side,tr("当前任务","This task"));
      menu.append(button(tr("＋ 新建机器人","＋ New bot"),()=>show()));
      for(const x of data.profiles){
        const row=button(x.name,()=>show(x.id),"bot-row"+(x.id===selected?" selected":""));
        row.append(el("small",x.id+" · "+(x.published?tr("已发布","Published"):tr("草稿","Draft")),"muted"));menu.append(row);
      }
      const current=data.profiles.find(x=>x.id===selected);
      const p=current || {id:"",name:"",models:b.bot_models?.filter(k=>data.models.includes(k)).slice(0,1)||[],role:"assistant"};
      const edit=card(center,current?tr("编辑配置","Edit bot"):tr("配置新机器人","New configuration"));
      const id=field(edit,tr("标识（字母、数字、点、短横线或下划线）","Bot ID"),"input",p.id,"bot-id");id.disabled=!!current;
      const name=field(edit,tr("显示名称","Display name"),"input",p.name,"bot-name");
      const role=field(edit,tr("角色","Role"),"select","","bot-role");
      role.add(option(tr("通用助手","Assistant"),"assistant"));role.add(option(tr("情感陪伴","Companion"),"companion"));role.add(option(tr("领域专家","Specialist"),"expert"));role.value=p.role;
      const domain=field(edit,tr("专业领域（专家必填）","Domain (required for experts)"),"input",p.domain,"bot-domain");
      const prompt=field(edit,tr("角色说明","Instructions"),"textarea",p.instructions,"bot-prompt");
      const channels=field(edit,tr("接入渠道","Channel"),"select");
      channels.add(option("API",""));for(const [k,v] of Object.entries(data.channels))channels.add(option(v+" · "+k,k));channels.value=p.channel||"";
      const models=field(edit,tr("模型别名，多个用逗号分隔","Model aliases, comma separated"),"input",p.models.join(", "),"bot-models");
      edit.append(el("small",tr("已注册 ","Registered ")+data.models.join(", ")+tr("。优先匹配领域和附件格式，同条件下优先低成本。"," · Match domain and attachments, then price."),"muted"));
      const group=field(edit,tr("群聊","Group chat"),"input",!!p.group,"bot-group");
      const team=field(edit,tr("协作成员的标识（最多 4 个，用逗号分隔）","Up to four published group bot IDs, comma separated"),"input",(p.team||[]).join(", "),"bot-team");
      const memory=field(edit,tr("允许私聊记忆","Allow private memory"),"input",!!p.memory,"bot-memory");
      group.onchange=()=>{memory.disabled=group.checked;team.disabled=!group.checked;};group.onchange();
      const knowledge=field(edit,tr("使用任务知识库","Use task knowledge"),"input",!!p.knowledge,"bot-kb");
      const save=async(published,remove=false)=>{
        const profile={id:id.value.trim(),name:name.value.trim(),role:role.value,domain:domain.value,instructions:prompt.value,models:list(models.value),channel:channels.value,group:group.checked,team:group.checked?list(team.value):[],memory:!group.checked&&memory.checked,knowledge:knowledge.checked,published};
        if(remove&&!window.confirm(tr("确认删除此机器人配置？","Delete this configuration?")))return;
        await api(path+"/bot-studio",{method:"PUT",body:{version:data.version,profile,delete:remove}});
        if(active===epoch)await show(remove?"":profile.id);
      };
      const actions=el("div","","section-actions");
      actions.append(button(p.published?tr("下架并存草稿","Unpublish"):tr("保存草稿","Save draft"),()=>save(false)),button(p.published?tr("更新并发布","Publish changes"):tr("发布","Publish"),()=>save(true),"bot-action"));
      if(current)actions.append(button(tr("删除","Delete"),()=>save(false,true)));
      edit.append(actions);
      if(p.published&&!p.channel){
        const chat=card(tools,tr("发送消息","Send a message"));
        const text=field(chat,tr("问题","Question"),"textarea","","bot-question");
        const file=field(chat,tr("图片、音视频、PDF 或文本，最多 8 MiB","Image, audio, video, PDF or text up to 8 MiB"),"input");
        file.type="file";file.accept="audio/*,image/*,video/*,.pdf,.json,.md,.txt,.csv";
        const result=el("div",tr("消息和回复会保存在任务记录中。","Messages and replies are saved with the task."),"bot-output");
        let key="",upload;
        text.oninput=()=>{key="";};file.onchange=()=>{key="";upload=null;};
        chat.append(button(tr("发送","Send"),async()=>{
          const f=file.files[0],question=text.value;
          if(!question.trim()) throw Error(tr("请填写问题","Enter a question"));
          if(f && f.size>8*1024*1024)throw Error("8 MiB max");
          key ||= crypto.randomUUID();
          const requestKey=key;
          result.textContent=tr("处理中…","Processing…");
          const attachments=[];
          if(f){
            upload ||= {artifact_id:"bot-"+crypto.randomUUID(),version_id:"v1"};
            const ref=upload;
            const buf=new Uint8Array(await f.arrayBuffer());
            let binary="";for(let i=0;i<buf.length;i+=8192)binary+=String.fromCharCode(...buf.subarray(i,i+8192));
            await api(path+"/contents",{method:"POST",body:{...ref,filename:f.name,content_type:f.type||"text/plain",content_base64:btoa(binary)}});
            attachments.push(ref);
          }
          let turn=await api(path+"/bots/"+p.id+"/messages",{method:"POST",headers:{"Idempotency-Key":requestKey},body:{text:question,attachments}});
          for(let n=0;n<150 && ["queued","running","pending"].includes(turn.status);n++){
            if(active!==epoch)return;
            await new Promise(resolve=>setTimeout(resolve,900));
            turn=await api(path+"/bot-turns/"+turn.id);
          }
          if(["failed","completed"].includes(turn.status))key="";
          const usage=(turn.model_usage||[]).map(u=>u.bot+" · "+u.model+" · "+(u.estimated?"≈":"")+(u.input_tokens+u.output_tokens)+" Token · ¥"+u.cost_micros/1e6);
          result.textContent=[turn.reply||turn.reason||turn.status,...(turn.sources||[]),...usage].join("\n");
          const fresh=await api(path+"/bot-studio");
          const nums=stats.querySelectorAll("strong"),s=fresh.status;
          nums[2].textContent=s.daily_bot_replies_used+" / "+b.daily_bot_replies;
          nums[3].textContent=s.daily_tokens_used+" / "+b.daily_tokens;
          nums[4].textContent="¥"+s.daily_cost_micros_used/1e6+" / ¥"+b.daily_cost_micros/1e6;
        },"bot-action"),result);
      }
      if(current&&p.memory&&!p.group&&!p.channel){
        const url=path+"/bots/"+p.id+"/memory";
        const mem=await api(url);
        const panel=card(tools,tr("我的私聊记忆","Private memory"));
        const fields=Object.entries({name:tr("称呼","Name"),preferences:tr("偏好","Preferences"),mood:tr("当前心情","Mood"),notes:tr("长期备注","Notes")}).map(([k,v])=>[k,field(panel,v,k==="notes"?"textarea":"input",mem[k])]);
        const update=async clear=>{
          const body={version:mem.version};if(!clear)for(const [k,v] of fields)body[k]=v.value;
          const saved=await api(url,{method:"PUT",body});mem.version=saved.version;
          if(clear)for(const [,v] of fields)v.value="";
          toast(tr("记忆已更新，任务历史保留","Memory updated. Task history retained."));
        };
        panel.append(button(tr("保存记忆","Save memory"),()=>update(false)),button(tr("清空记忆","Clear memory"),()=>update(true)));
      }
      const docs=card(tools,tr("任务知识库","Task knowledge"));
      docs.append(el("small",tr("仅上传允许机器人向本任务读者引用的内容。","Only add material that can be quoted to task readers."),"muted"));
      let items=lib.documents||[];
      const files=el("div");docs.append(files);
      const updateDocs=async next=>{
        const saved=await api(path+"/bot-knowledge",{method:"PUT",body:{version:lib.version,documents:next}});
        lib.version=saved.version;items=next;renderDocs();
      };
      function renderDocs(){
        files.replaceChildren();
        for(const doc of items)files.append(button("× "+doc.title,()=>{if(window.confirm(tr("移除此文档？","Remove this document?")))return updateDocs(items.filter(d=>d.id!==doc.id));}));
      }
      renderDocs();
      const title=field(docs,tr("标题","Title"),"input","","bot-doc-title");
      const body=field(docs,tr("正文","Contents"),"textarea","","bot-doc-body");
      const src=field(docs,tr("从本机导入文本","Import local text"),"input");src.type="file";src.accept=".txt,.md,.csv,.json";
      src.onchange=async()=>{const f=src.files[0];if(!f)return;if(f.size>262144){toast("256 KiB max");return;} title.value=f.name;body.value=await f.text();};
      docs.append(button(tr("添加文档","Add document"),async()=>{await updateDocs([...items,{id:crypto.randomUUID(),title:title.value,text:body.value}]);title.value="";body.value="";src.value="";}));
      const query=field(docs,tr("检索测试","Search"),"input");
      const results=el("div","","muted");
      docs.append(button(tr("检索","Search"),async()=>{
        if(!query.value.trim())return;
        const hits=(await api(path+"/bot-knowledge?q="+encodeURIComponent(query.value))).hits||[];
        results.textContent=hits.map(h=>h.title+" · "+h.text).join("\n")||tr("未命中","No matches");
      }),results);
    }catch(e){if(active===epoch)root.replaceChildren(el("p",e.message,"payment-warning"));}
  }
  task.onchange=()=>show();$("bot-refresh").onclick=load;
  panelLoaders["bots-panel"]=load;
  for (const event of ["portal-auth-expired","portal-bearer-connected","portal-logout"])document.addEventListener(event,()=>{epoch++;root.replaceChildren();task.replaceChildren();});
})();
