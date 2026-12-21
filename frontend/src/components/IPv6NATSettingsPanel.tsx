import { Alert } from './ui/alert'
import { Card } from './ui/card'
import { Button } from './ui/button'
import { Label } from './ui/label'
import { Switch } from './ui/switch'
import { Input } from './ui/input'
import { useEffect, useState } from 'react'
import { RefreshCw, Save } from 'lucide-react'
import { useDialog } from './Dialog'
import { useLanguage } from '../contexts/LanguageContext'
import { getIPv6NATSettings, updateIPv6NATSettings, type IPv6NATSettings, type IPv6NATStatus } from '../services/api'

export default function IPv6NATSettingsPanel({ onSaved }: { onSaved?: () => void }) {
  const dialog = useDialog()
  const { language } = useLanguage()
  const en = language === 'en'
  const [status, setStatus] = useState<IPv6NATStatus | null>(null)
  const [draft, setDraft] = useState<IPv6NATSettings>({ enabled: false, subnet: 'fd42:636c:6963::/64', interface: '' })
  const [saving, setSaving] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const load = async () => {
    setLoading(true)
    setError('')
    try {
      const result = (await getIPv6NATSettings()).data.data
      if (!result) throw new Error('Missing IPv6 NAT settings')
      setStatus(result)
      setDraft(result.settings)
    } catch (err: unknown) {
      setStatus(null)
      setError(apiError(err, en ? 'Could not load IPv6 NAT settings' : '无法读取 IPv6 NAT 设置'))
    } finally { setLoading(false) }
  }
  useEffect(() => { void load() }, [])
  const save = async () => {
    if (loading || saving || !status) return
    const subnet = draft.subnet.trim()
    const uplink = (draft.interface || '').trim()
    if (!isULASubnet(subnet)) {
      setError(en ? 'Enter a valid private IPv6 ULA /64 subnet' : '请输入有效的 IPv6 ULA /64 内网网段')
      return
    }
    if (uplink && (!/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$/.test(uplink) || uplink === 'lo' || uplink === 'lxcbr0')) {
      setError(en ? 'Enter a valid external interface name, or leave it blank' : '请输入有效的出口网卡名称，或留空自动检测')
      return
    }
    setSaving(true)
    setError('')
    try {
      const result = (await updateIPv6NATSettings({ ...draft, subnet, interface: uplink })).data.data
      if (!result) throw new Error('Missing IPv6 NAT settings')
      setStatus(result)
      setDraft(result.settings)
      void dialog.alert(en ? 'Saved' : '已保存', en ? 'IPv6 NAT settings updated.' : 'IPv6 NAT 设置已更新。')
      onSaved?.()
    } catch (err: unknown) {
      setError(apiError(err, en ? 'Could not save IPv6 NAT settings' : 'IPv6 NAT 设置保存失败'))
    } finally { setSaving(false) }
  }
  const fieldClass = 'mt-1 w-full px-3 py-2 text-sm'
  return (
    <Card className="">
      <div className="flex items-center justify-between gap-3 border-b border-border px-5 py-4">
        <div>
          <h2 className="font-medium text-foreground">{en ? 'LXC IPv6 NAT' : 'LXC IPv6 NAT'}</h2>
          <p className="mt-1 text-xs leading-5 text-muted-foreground">{en ? 'When enabled, bridged LXC containers share the host IPv6 address by default, even with a single /128. Select a dedicated public IPv6 during creation to use it for inbound and outbound traffic.' : '启用后，网桥模式的 LXC 默认共享宿主机 IPv6，宿主机只有单个 /128 时也能使用。创建时勾选独立公网 IPv6，入站和出站就使用分配的公网地址。'}</p>
        </div>
        <Button variant="ghost" type="button" onClick={() => void load()} disabled={loading || saving} className="h-auto p-2" aria-label={en ? 'Refresh IPv6 NAT' : '刷新 IPv6 NAT'}><RefreshCw className={`h-4 w-4  ${loading ? "animate-spin" : ""}`} /></Button>
      </div>
      <div className="space-y-4 p-5">
        {error && <Alert variant="destructive" role="alert" className="px-3 py-2 text-sm">{error}</Alert>}
        {status && <div className="text-xs text-muted-foreground">{status.host_address ? `${status.interface} · ${status.host_address} · ${status.bridge} ${status.gateway}` : status.reason}</div>}
        <Label className="flex items-center gap-2 text-sm text-foreground">
          <Switch checked={draft.enabled} disabled={loading || saving || !status} onCheckedChange={enabled => setDraft(value => ({ ...value, enabled }))} />
          {en ? 'Enable IPv6 NAT bridge' : '启用 IPv6 NAT 网桥'}
        </Label>
        <fieldset disabled={!status} className="grid min-w-0 gap-4 sm:grid-cols-2">
          <Label className="text-xs font-medium text-muted-foreground">{en ? 'Private IPv6 subnet (ULA /64)' : '内网 IPv6 网段（ULA /64）'}<Input className={`${fieldClass} h-auto`} value={draft.subnet} disabled={loading || saving} onChange={event => setDraft(value => ({ ...value, subnet: event.target.value }))} placeholder="fd42:636c:6963::/64" /></Label>
          <Label className="text-xs font-medium text-muted-foreground">{en ? 'Uplink interface (blank = automatic)' : '出口网卡（留空自动检测）'}<Input className={`${fieldClass} h-auto`} value={draft.interface || ''} disabled={loading || saving} onChange={event => setDraft(value => ({ ...value, interface: event.target.value }))} placeholder={status?.interface || 'eth0'} /></Label>
        </fieldset>
        <p className="text-xs leading-5 text-muted-foreground">{en ? 'Shared IPv6 ports follow IPv4 mappings by default. You can manage them separately in container details. This setting also applies to existing bridged LXC containers without a dedicated public IPv6. KVM is unaffected.' : '共享 IPv6 的端口默认同步 IPv4 映射，可在容器详情中单独管理。此设置也会应用到没有独立公网 IPv6 的已有网桥 LXC 容器，不影响 KVM。'}</p>
        <div className="flex justify-end"><Button variant="default" type="button" onClick={() => void save()} disabled={loading || saving || !status} className="h-auto inline-flex items-center gap-2 px-4 py-2 text-sm"><Save className="h-4 w-4" />{saving ? (en ? 'Saving…' : '保存中…') : (en ? 'Save' : '保存')}</Button></div>
      </div>
    </Card>
  )
}

function isULASubnet(value: string) {
  const match = /^([a-fA-F0-9:]+)\/64$/.exec(value)
  if (!match || !/^f[cd][a-fA-F0-9]{2}$/i.test(match[1].split(':')[0])) return false
  try {
    new URL(`http://[${match[1]}]/`)
    return true
  } catch {
    return false
  }
}

function apiError(error: unknown, fallback: string) {
  return (error as { response?: { data?: { message?: string } } })?.response?.data?.message || fallback
}
