// Typed client wrapper: one function per engine/platform method, results
// validated into the shapes of api/types.ts.

import { getTransport } from "./transport";
import {
  parseConfig,
  parseKeyCheck,
  parseKeyFile,
  parseLogsPage,
  parsePlatformInfo,
  parseServer,
  parseSettings,
  parseState,
} from "./validate";
import type { Config, KeyCheck, KeyFile, LogsPage, PlatformInfo, Server, Settings } from "./types";

export interface LogsParams { afterSeq?: number; limit?: number }

export const client = {
  configGet(): Promise<Config> {
    return getTransport().then((t) => t.call("config.get").then(parseConfig));
  },
  serverSave(server: Server): Promise<Server> {
    return getTransport().then((t) => t.call("server.save", { server }).then(parseServer));
  },
  serverDelete(id: string): Promise<void> {
    return getTransport().then((t) => t.call("server.delete", { id })).then(() => undefined);
  },
  serverRetry(id: string): Promise<void> {
    return getTransport().then((t) => t.call("server.retry", { id })).then(() => undefined);
  },
  tunnelSetEnabled(id: string, enabled: boolean): Promise<void> {
    return getTransport().then((t) => t.call("tunnel.setEnabled", { id, enabled })).then(() => undefined);
  },
  hostkeyConfirm(serverId: string, fingerprint: string): Promise<void> {
    return getTransport().then((t) => t.call("hostkey.confirm", { serverId, fingerprint })).then(() => undefined);
  },
  settingsSave(settings: Settings): Promise<Settings> {
    return getTransport().then((t) => t.call("settings.save", { settings }).then(parseSettings));
  },
  stateGet(): Promise<ReturnType<typeof parseState>> {
    return getTransport().then((t) => t.call("state.get").then(parseState));
  },
  logsGet(params: LogsParams): Promise<LogsPage> {
    return getTransport().then((t) => t.call("logs.get", params).then(parseLogsPage));
  },
  logsClear(): Promise<void> {
    return getTransport().then((t) => t.call("logs.clear")).then(() => undefined);
  },
  platformGet(): Promise<PlatformInfo> {
    return getTransport().then((t) => t.call("platform.get").then(parsePlatformInfo));
  },
  platformOpenUrl(url: string): Promise<void> {
    return getTransport().then((t) => t.call("platform.openUrl", { url })).then(() => undefined);
  },
  platformBatteryGuide(): Promise<void> {
    return getTransport().then((t) => t.call("platform.batteryGuide")).then(() => undefined);
  },
  /** Null when the user cancelled the file picker. */
  platformImportPrivateKey(): Promise<KeyFile | null> {
    return getTransport().then((t) => t.call("platform.importPrivateKey").then(parseKeyFile));
  },
  /** Neither call may get an answer: the window goes away with the program. */
  platformRestart(): Promise<void> {
    return getTransport().then((t) => t.call("platform.restart")).then(() => undefined);
  },
  platformQuit(): Promise<void> {
    return getTransport().then((t) => t.call("platform.quit")).then(() => undefined);
  },
  keyCheck(privateKey: string, keyPassphrase: string): Promise<KeyCheck> {
    return getTransport().then((t) => t.call("key.check", { privateKey, keyPassphrase }).then(parseKeyCheck));
  },
};
