import history from './history'
import adminAccessKeys from './adminAccessKeys'
import mcp from './mcp'
import login from './login'
import channelMonitorV2 from './channelMonitorV2'
import batchImage from './batchImage'
import admin from './admin'
import misc from './misc'

export default {
  history,
  adminAccessKeys,
  mcp,
  ...login,
  ...channelMonitorV2,
  ...batchImage,
  admin,
  ...misc,
}
