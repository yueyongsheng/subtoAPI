import { apiClient } from './client'

export interface GroupQR {
  image: string
  mime: 'image/png' | 'image/jpeg'
  expires_on: string
}

export interface SupportQRView {
  current: GroupQR | null
  expired: boolean
  server_time: string
}

export interface SupportQRHistory {
  revision: number
  current: GroupQR | null
  previous: GroupQR | null
  server_time: string
}

export function groupQRSource(qr: GroupQR) {
  return `data:${qr.mime};base64,${qr.image}`
}

const adminPath = '/admin/settings/support-wechat'
export const supportQR = {
  async get() {
    return (await apiClient.get<SupportQRView>('/support/wechat')).data
  },
  async history() {
    return (await apiClient.get<SupportQRHistory>(adminPath)).data
  },
  async publish(revision: number, file: File, expiresOn: string) {
    return (await apiClient.put<SupportQRHistory>(adminPath, file, {
      params: { revision, expires_on: expiresOn },
      headers: { 'Content-Type': 'application/octet-stream' }
    })).data
  },
  async restore(revision: number) {
    return (await apiClient.post<SupportQRHistory>(adminPath + '/restore', null, { params: { revision } })).data
  }
}
