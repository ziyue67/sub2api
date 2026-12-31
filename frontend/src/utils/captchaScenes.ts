export const scenes = ['login','register','email','reset','oauth','key','probe','draw','redeem'] as const
export type Scene = typeof scenes[number]
export const providers = ['turnstile','tencent','aliyun'] as const
export type Provider = typeof providers[number]
export interface Rule { enabled: boolean; providers: Provider[]; mode: 'all' | 'any' }
export type Rules = Record<Scene,Rule>
export const providerNames = {turnstile:'Cloudflare',tencent:'Tencent',aliyun:'Aliyun'}
export function defaultRules(active: Provider[], probe: boolean): Rules {
  return Object.fromEntries(scenes.map(key => {
    const enabled = key === 'probe' ? probe : key === 'oauth' ? active.some(p => p !== 'turnstile') : ['login','register','email','reset'].includes(key)
    return [key,{ enabled: enabled && active.length>0, mode:'all', providers:enabled ? [...active] : [] }]
  })) as Rules
}
export function sceneOf(url:string): Scene | undefined {
  const path = url.split('?')[0].replace(/\/$/,'')
  switch(path){
    case '/auth/login':
    case '/auth/passkey/login/begin': return 'login'
    case '/auth/register': return 'register'
    case '/auth/send-verify-code':
    case '/auth/oauth/pending/send-verify-code': return 'email'
    case '/auth/forgot-password': return 'reset'
    case '/keys': return 'key'
    case '/user/upload-probe/tickets': return 'probe'
    case '/redeem': return 'redeem'
  }
  if (/^\/auth\/oauth\/[\w-]+\/start$/.test(path)) return 'oauth'
  if (/^\/auth\/oauth\/[\w-]+\/(create-account|complete-registration)$/.test(path)) return 'register'
  if (/^\/lottery\/pools\/\d+\/draw$/.test(path)) return 'draw'
}
type Ask = (name:Scene,signal?:AbortSignal)=>Promise<string>
let ask: Ask | undefined
export function setupCaptchaPrompt(handler?:Ask){ ask=handler }
export async function requestSceneProof(url:string,signal?:AbortSignal){
  const name=sceneOf(url)
  return name && ask ? ask(name,signal) : ''
}
