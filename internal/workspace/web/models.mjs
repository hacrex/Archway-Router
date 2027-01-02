// Classifications are operator-declared and key/policy-filtered, not guesses
// from provider names or proof that a model runs offline.
export function routeSummary(profile) {
  const targets=Array.isArray(profile?.targets)?profile.targets:[];
  const classes=new Set(targets.map(t=>["local","cloud"].includes(t.execution)?t.execution:"unknown"));
  const execution=!targets.length?"No eligible targets":classes.size>1?"Mixed / uncertain":classes.has("local")?"Local (declared)":classes.has("cloud")?"Cloud (declared)":"Unknown";
  const features=["chat","streaming","tools","structured_output","vision","audio","embeddings","reasoning"].map(name=>{
    const values=targets.map(t=>t.capabilities?.effective?.[name]);
    const status=!values.length?"unknown":values.every(v=>v==="supported")?"supported":values.every(v=>v==="unsupported")?"unsupported":values.includes("supported")?"varies":"unknown";
    return {name,status};
  });
  const limits=targets.map(t=>t.capabilities?.max_output_tokens);
  const localEnforced=profile?.require_local_supported===true&&(profile.network_policy==="local_only"||profile.client_network_policy==="local_only");
  return {localEnforced,execution,features,targetCount:targets.length,requireKnown:profile?.require_known_capabilities===true,maxOutput:limits.length&&limits.every(x=>Number.isSafeInteger(x)&&x>0)?Math.min(...limits):null};
}
