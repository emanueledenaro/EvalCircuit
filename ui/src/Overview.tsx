import {useState} from 'react';
import type {Suite} from './types';

const paths = [
'M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z',
'M3 7h6m4 0h8M3 17h11m4 0h3M9 4v6M17 14v6',
'M4 6a8 3 0 1 0 16 0a8 3 0 1 0-16 0v12c0 4 16 4 16 0V6M4 12c0 4 16 4 16 0',
'M12 3 2 8l10 5 10-5zM2 12l10 5 10-5M2 16l10 5 10-5',
'M3 6h13l-3-3m3 3-3 3M21 18H8l3 3m-3-3 3-3M4 11v9M20 4v9',
'M4 3v18h17M9 16v-5M14 16V5M19 16V8',
'M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5',
'M12 15V3m-5 5 5-5 5 5M4 15v5h16v-5',
'M6 4v16l14-8z',
'M4 16 16 4l4 4L8 20H4zM13 7l4 4',
'M5 12h14m-6-6 6 6-6 6',
'M5 9l7 7 7-7',
'M4 12a8 8 0 1 0 16 0 8 8 0 1 0-16 0M12 8v5m0 3v.1'
];
export function Icon({i}:{i:number}){
 return <svg aria-hidden="true" width="18" height="18" viewBox="0 0 24 24" fill={i===8?'currentColor':'none'} stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round"><path d={paths[i]}/></svg>
}
export function Overview({suite,go,update}:{suite:Suite;go:(n:number)=>void;update:(x:Partial<Suite>)=>void}){
 const [edit,setEdit]=useState(false);
 const [filter,setFilter]=useState('all');
 const rows=suite.cases.filter(c=>filter==='all'||(filter==='critical'?c.critical:c.split===filter));
 const metrics=[
 ['Casi di test',suite.cases.length,2],
 ['Varianti',suite.variants.length,3],
 ['Controlli',suite.graders.length,3],
 ['Soglia di accuratezza',suite.accuracy_floor+'%',1]
 ] as const;
 return <>
 <div className="headline">
 <div><h1>{suite.name||'Nuova valutazione'} <button className="edit" aria-label="Modifica nome e obiettivo" onClick={()=>setEdit(!edit)}><Icon i={9}/></button></h1>
 <p>{suite.objective}</p></div></div>
 {edit&&<form className="card" onSubmit={e=>{e.preventDefault();const f=new FormData(e.currentTarget);update({name:String(f.get('name')),objective:String(f.get('objective'))});setEdit(false)}}>
 <div className="grid"><label className="field">Nome<input required name="name" defaultValue={suite.name}/></label>
 <label className="field">Obiettivo<input name="objective" defaultValue={suite.objective}/></label></div>
 <div className="actions"><button className="primary">Salva</button><button type="button" onClick={()=>setEdit(false)}>Annulla</button></div></form>}
 <div className="numbers">{metrics.map(([label,value,target],i)=><button key={label} onClick={()=>go(target)}><span><Icon i={[2,3,1,5][i]}/>{label}</span><b>{value}</b></button>)}</div>
 <section className="card preview">
 <div className="row"><h2>Casi di test</h2><button className="link" onClick={()=>go(2)}>Modifica dataset <Icon i={10}/></button></div>
 <div className="tabs">{[['all','Tutti'],['dev','Sviluppo'],['holdout','Verifica'],['critical','Critici']].map(([key,title])=><button key={key} aria-pressed={filter===key} onClick={()=>setFilter(key)}>{title}</button>)}</div>
 <div className="casehead line"><span>ID</span><span>Richiesta</span><span>Gruppo</span><span>Priorità</span></div>
 {rows.map((c,i)=><details key={c.id+i}><summary className="line"><code>{c.id}</code><span>{String(c.messages?.at(-1)?.content??(typeof c.input==='string'?c.input:JSON.stringify(c.input))??'—')}</span><span>{({dev:'Sviluppo',holdout:'Verifica',live:'Live'} as Record<string,string>)[c.split]||c.split}</span><span className={c.critical?'critical':''}>{c.critical?'Critica':'Normale'}</span><Icon i={11}/></summary>
 <div className="answers"><div>Risposta attesa<pre>{JSON.stringify(c.expected??c.expected_tools??null,null,2)}</pre></div>
 {Object.entries(c.replay||{}).map(([id,r])=><div key={id}>{id}<pre>{JSON.stringify(r.output??r.tool_calls??null,null,2)}</pre></div>)}</div></details>)}
 {!rows.length&&<p className="muted">Nessun caso in questo gruppo.</p>}
 </section>
 </>
}
