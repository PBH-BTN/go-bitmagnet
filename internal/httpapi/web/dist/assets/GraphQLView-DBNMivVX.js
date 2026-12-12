import{m as N}from"./index-C0v0PL8Q.js";import{ah as V,a9 as P,B as C,a0 as U,aX as $,at as W,ae as j,aL as z,bk as Z,ay as _,aQ as ee,ab as G,aD as ae,af as te,ar as M,aY as le}from"./arco-tzIwMKRm.js";import{p as ne,a as re,g as oe}from"./graphql-D874O6w4.js";import{d as se,a as u,c as ue,e as ie,h as i,j as h,l as o,x as r,s as t,ae as a,u as d,q as m,v as w,t as O,F as R,O as de}from"./vendor-B-We0IVC.js";const ve={class:"console graphql"},pe={class:"between"},ye={class:"graphql-grid"},me={class:"editor"},fe={class:"between"},ce={class:"between"},be={class:"muted"},ge={tabindex:"0","aria-label":"响应内容"},xe=se({__name:"GraphQLView",props:{api:{type:Function},admin:{type:Boolean},basic:{type:Boolean}},setup(D){const c=D,k=[{label:"搜索种子",query:`query Catalog($input: TorrentContentSearchQueryInput!) {
  torrentContent {
    search(input: $input) {
      totalCount
      hasNextPage
      items {
        infoHash
        torrent { name size magnetUri }
      }
    }
  }
}`,variables:{input:{queryString:"",limit:10}}},{label:"服务与工作进程",query:`query Server {
  version
  health { status checks { key status timestamp } }
  workers { listAll { workers { key started } } }
}`,variables:{}},{label:"查看类型与字段",query:`query Fields($name: String!) {
  __type(name: $name) {
    name
    fields {
      name
      args { name type { kind name ofType { name } } }
      type { kind name ofType { name } }
    }
  }
}`,variables:{name:"Query"}},...c.basic?[]:[{label:"内容分面",query:`query Facets($input: TorrentContentSearchQueryInput!) {
  torrentContent {
    search(input: $input) {
      totalCount
      aggregations {
        contentType { value label count }
        videoResolution { value label count }
        releaseYear { value count }
      }
    }
  }
}`,variables:{input:{limit:1}}}],...!c.basic&&c.admin?[{label:"队列任务",query:`query Jobs($input: QueueJobsQueryInput!) {
  queue {
    jobs(input: $input) {
      totalCount
      hasNextPage
      items { id queue status running createdAt ranAt processed }
    }
  }
}`,variables:{input:{limit:10}}}]:[]],y=u(k[0].query),b=u(JSON.stringify(k[0].variables,null,2)),q=u(""),f=u(""),x=u(!1),v=u(""),s=u(!1),J=u(0),S=u(""),g=u(""),B=u(""),A=ue(()=>JSON.stringify([y.value,b.value,q.value]));let T;function K(l){y.value=k[l].query,b.value=JSON.stringify(k[l].variables,null,2),q.value=f.value=v.value=""}function E(){const l=re(y.value);let e;try{e=JSON.parse(b.value.trim()||"{}")}catch{throw new Error("变量 JSON 格式有误。")}if(!e||typeof e!="object"||Array.isArray(e))throw new Error("变量必须是 JSON 对象。");return{ast:l,vars:e}}function Y(){v.value="";try{const{ast:l,vars:e}=E();y.value=ne(l),b.value=JSON.stringify(e,null,2)}catch(l){v.value=N(l)}}async function Q(l){try{await navigator.clipboard.writeText(l),le.success("已复制到剪贴板")}catch{S.value=l}}function F(){const{ast:l,vars:e}=E(),n=q.value.trim(),p=oe(l,n||void 0);if(!p)throw new Error("请选择有效的操作名。包含多个操作时必须填写操作名。");const L=JSON.stringify({query:y.value,variables:e,operationName:n||void 0});if(new TextEncoder().encode(L).length>32768)throw new Error("请求体超过 32 KiB，请缩短查询或变量。");return{node:p,body:L}}function H(){v.value="";try{Q(F().body)}catch(l){v.value=N(l)}}function X(){if(!s.value){v.value="";try{const{node:l,body:e}=F();if(l.operation==="subscription")throw new Error("当前端点不支持订阅。");if(l.operation==="mutation"){if(c.basic||!c.admin)throw new Error("修改操作仅对完整模式的管理员开放。");g.value=e}else I(e)}catch(l){v.value=N(l)}}}async function I(l){if(!l||s.value)return;g.value="";const{signal:e}=T=new AbortController;s.value=!0,x.value=!1,f.value="",B.value=A.value;const n=performance.now();try{const p=await c.api("/graphql",{method:"POST",headers:{"Content-Type":"application/json"},body:l,signal:e});if(e.aborted)return;x.value=!!p.errors?.length,f.value=JSON.stringify(p,null,2)}catch(p){v.value=e.aborted?"已停止等待响应。已提交的修改可能仍会生效。":N(p)}finally{J.value=Math.round(performance.now()-n),s.value=!1}}return ie(()=>T?.abort()),(l,e)=>(i(),h("div",ve,[o("div",pe,[r(a(P),null,{default:t(()=>[e[11]||(e[11]=o("h1",null,"GraphQL 控制台",-1)),r(a(V),{color:"arcoblue"},{default:t(()=>[...e[10]||(e[10]=[d("POST /graphql",-1)])]),_:1})]),_:1}),e[12]||(e[12]=o("span",{class:"muted"},"沿用当前登录身份 · 请求上限 32 KiB",-1))]),o("div",ye,[r(a(G),{bordered:!1,title:"编辑请求"},{extra:t(()=>[r(a(_),{class:"example",placeholder:"载入示例",disabled:s.value,onChange:e[0]||(e[0]=n=>K(Number(n)))},{default:t(()=>[(i(),h(R,null,de(k,(n,p)=>r(a(ee),{key:p,value:p},{default:t(()=>[d(w(n.label),1)]),_:2},1032,["value"])),64))]),_:1},8,["disabled"])]),default:t(()=>[o("div",me,[o("div",fe,[e[14]||(e[14]=o("strong",null,"查询文档",-1)),r(a(C),{type:"text",size:"small",disabled:s.value,onClick:Y},{icon:t(()=>[r(a(U))]),default:t(()=>[e[13]||(e[13]=d("格式化",-1))]),_:1},8,["disabled"])]),r(a($),{class:"query-code",modelValue:y.value,"onUpdate:modelValue":e[1]||(e[1]=n=>y.value=n),readonly:s.value,placeholder:"输入 GraphQL 查询","textarea-attrs":{"aria-label":"查询文档",spellcheck:!1}},null,8,["modelValue","readonly"]),e[18]||(e[18]=o("strong",null,"变量（JSON）",-1)),r(a($),{class:"vars-code",modelValue:b.value,"onUpdate:modelValue":e[2]||(e[2]=n=>b.value=n),readonly:s.value,"textarea-attrs":{"aria-label":"查询变量",spellcheck:!1}},null,8,["modelValue","readonly"]),r(a(W),{modelValue:q.value,"onUpdate:modelValue":e[3]||(e[3]=n=>q.value=n),placeholder:"操作名，包含多个操作时必填","allow-clear":"",disabled:s.value},null,8,["modelValue","disabled"]),v.value?(i(),m(a(j),{key:0,type:"error"},{default:t(()=>[d(w(v.value),1)]),_:1})):O("",!0),o("div",ce,[r(a(C),{disabled:!y.value.trim(),onClick:H},{icon:t(()=>[r(a(z))]),default:t(()=>[e[15]||(e[15]=d("复制请求体",-1))]),_:1},8,["disabled"]),s.value?(i(),m(a(C),{key:0,status:"warning",onClick:e[4]||(e[4]=n=>a(T)?.abort())},{default:t(()=>[...e[16]||(e[16]=[d("停止等待",-1)])]),_:1})):(i(),m(a(C),{key:1,type:"primary",disabled:!y.value.trim(),onClick:X},{icon:t(()=>[r(a(Z))]),default:t(()=>[e[17]||(e[17]=d("执行",-1))]),_:1},8,["disabled"]))])])]),_:1}),r(a(G),{class:"response",bordered:!1,title:"响应"},{extra:t(()=>[r(a(C),{type:"text",disabled:!f.value,onClick:e[5]||(e[5]=n=>Q(f.value))},{icon:t(()=>[r(a(z))]),default:t(()=>[e[19]||(e[19]=d("复制响应",-1))]),_:1},8,["disabled"])]),default:t(()=>[s.value?(i(),m(a(ae),{key:0,class:"empty",tip:"等待响应"})):f.value?(i(),h(R,{key:1},[r(a(P),{wrap:""},{default:t(()=>[r(a(V),{color:x.value?"red":"green"},{default:t(()=>[d(w(x.value?"包含错误":"执行成功"),1)]),_:1},8,["color"]),o("span",be,w(J.value)+" ms",1),A.value!==B.value?(i(),m(a(V),{key:0,color:"orange"},{default:t(()=>[...e[20]||(e[20]=[d("输入已修改",-1)])]),_:1})):O("",!0)]),_:1}),o("pre",ge,w(f.value),1)],64)):(i(),m(a(te),{key:2,class:"empty",description:"点击执行后查看响应"},{image:t(()=>[r(a(U))]),_:1}))]),_:1})]),g.value?(i(),m(a(M),{key:0,visible:"",title:"确认执行修改操作",width:"min(94vw,550px)","ok-text":"确认执行","ok-button-props":{status:"danger"},onOk:e[6]||(e[6]=n=>I(g.value)),onCancel:e[7]||(e[7]=n=>g.value="")},{default:t(()=>[r(a(j),{type:"warning"},{default:t(()=>[...e[21]||(e[21]=[d("此操作会修改服务端数据。删除、队列清理及工作流中的 delete 规则可能造成无法恢复的更改。请先核对请求和变量。",-1)])]),_:1}),o("pre",null,w(g.value),1)]),_:1})):O("",!0),S.value?(i(),m(a(M),{key:1,visible:"",title:"手动复制",width:"min(94vw,540px)",footer:!1,onCancel:e[9]||(e[9]=n=>S.value="")},{default:t(()=>[r(a($),{"model-value":S.value,readonly:"","auto-size":{minRows:3,maxRows:10},onFocus:e[8]||(e[8]=n=>n.target.select())},null,8,["model-value"])]),_:1})):O("",!0)]))}});export{xe as default};
