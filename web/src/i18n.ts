const en = {
  connecting: "Connecting…",
  reconnecting: "Reconnecting…",
  requestFailed: "The change could not be saved.",
  dismiss: "Dismiss",
  name: "Name",
  load: "Load",
  addMenu: "Add to this computer",
  thisComputer: "This computer",
  online: "Online",
  offline: "Offline",
  incompatible: "Version mismatch",
  updateThis: "Update AgentTree on this computer.",
  updateThat: "Update AgentTree on that computer.",
  cpu: "CPU",
  memory: "Memory",
  gpu: "GPU",
  vram: "VRAM",
  notAvailable: "Not available",
};

export type Text = typeof en;

const zhTW: Text = {
  connecting: "連線中…",
  reconnecting: "重新連線中…",
  requestFailed: "無法儲存變更。",
  dismiss: "關閉",
  name: "名稱",
  load: "負載",
  addMenu: "新增到這台電腦",
  thisComputer: "這台電腦",
  online: "在線",
  offline: "離線",
  incompatible: "版本不相容",
  updateThis: "請更新這台電腦的 AgentTree。",
  updateThat: "請更新那台電腦的 AgentTree。",
  cpu: "CPU",
  memory: "記憶體",
  gpu: "GPU",
  vram: "VRAM",
  notAvailable: "無法取得",
};

/** The interface text for the browser's language. */
export const text: Text = navigator.language.toLowerCase().startsWith("zh") ? zhTW : en;
