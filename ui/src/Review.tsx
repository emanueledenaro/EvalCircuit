import {useState} from 'react';
type Item={id:string;domanda:string;documenti:string[];risposta:string;verdetto_umano:string|null;note_umane:string;verdetto_proposto:string;motivazione:string};
type ReviewData={casi:Item[]};
const initial=(window as Window & {calibration?:ReviewData}).calibration;
export function Review({save}:{save:(name:string,value:unknown)=>void}){
 const [data,setData]=useState(initial);
 const [index,setIndex]=useState(0);
 const [error,setError]=useState('');
 const c=data?.casi[index];
 const count=data?.casi.filter(x=>x.verdetto_umano).length;
 function update(patch:Partial<Item>){
   if(data)setData({...data,casi:data.casi.map((x,i)=>i===index?{...x,...patch}:x)});
 }
 return <>
 <div className="card">
 <div className="row"><h2>Calibrazione italiana</h2>
 <button disabled={!data} onClick={()=>save('calibrazione-revisione-umana.json',data)}>Salva revisione</button></div>
 <p className="muted">Valuta la risposta usando solo i documenti. Salva il file prima di chiudere la pagina.</p>
 {data&&c&&<>
 <div className="row"><label>Scegli caso <select value={index} onChange={e=>setIndex(+e.target.value)}>{data.casi.map((x,i)=><option key={i} value={i}>{x.id}{x.verdetto_umano?' ✓':''}</option>)}</select></label>
 <span>{count} di {data.casi.length} valutati</span></div>
 <div className="bar"><i style={{width:100*(count||0)/data.casi.length+'%'}}/></div>
 <h3>{c.domanda}</h3>
 <div className="item-card">{c.documenti.map((d,i)=><p key={i}>{d}</p>)}</div>
 <h3>Risposta da valutare</h3><p>{c.risposta}</p>
 <div className="actions">{['correct','incorrect',null].map((v,i)=><button key={i} aria-pressed={c.verdetto_umano===v} onClick={()=>update({verdetto_umano:v})}>{['Corretta','Errata','Da rivedere'][i]}</button>)}</div>
 <label className="field">Note<textarea value={c.note_umane||''} onChange={e=>update({note_umane:e.target.value})}/></label>
 {c.verdetto_umano&&<details key={index}><summary>Confronta con la proposta di Claude</summary><p>{c.verdetto_proposto} · {c.motivazione}</p></details>}
 <footer><button disabled={!index} onClick={()=>setIndex(index-1)}>Precedente</button>
 <button className="primary" disabled={index>=data.casi.length-1} onClick={()=>setIndex(index+1)}>Caso successivo →</button></footer>
 </>}
 </div>
 <details className="card" open={!data}><summary>Riprendi da un file di calibrazione</summary><p>Il caricamento sostituisce le risposte in memoria. Salva prima la revisione.</p>
 <input type="file" accept=".json" onChange={async e=>{
 const f=e.target.files?.[0];if(!f)return;
 try{const x=JSON.parse(await f.text());
 if(!Array.isArray(x.casi)||!x.casi.length||!x.casi.every((r:Item)=>r.id.startsWith('cal-')&&Array.isArray(r.documenti)&&typeof r.domanda==='string'&&typeof r.risposta==='string'))throw Error();
 setData(x);setIndex(0);setError('')}catch{setError('Serve il file di revisione umana della calibrazione.')}
 }}/><p role="status">{error}</p></details>
 </>
}
