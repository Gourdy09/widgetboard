import { h } from "../dom.js";
import { compareSemver } from "../../core/semver.js";

export const networkChips = (hosts = []) =>
  hosts.length
    ? h("div", { class: "chips" }, hosts.map((host) => h("span", { class: "chip chip-net", title: "Can send requests to this host" }, host)))
    : h("span", { class: "meta-line" }, "No network access");

export const statusBadge = (item) => {
  const map = {
    ok: ["Running", "badge-ok"], disabled: ["Turned off", ""], incompatible: ["Incompatible", "badge-warn"], broken: ["Damaged", "badge-bad"],
  };
  const [label, cls] = map[item.status] ?? [item.status, ""];
  return h("span", { class: `badge ${cls}`, title: item.problem || "" }, label);
};

export const emptyState = (title, text, ...actions) =>
  h("div", { class: "empty-state" }, h("strong", {}, title), h("span", {}, text), actions.length ? h("div", { class: "btn-group", style: { marginTop: "8px" } }, actions) : null);

// Why a registry version cannot run on this WidgetBoard, or "".
export function incompatibility(version, host) {
  if (host.apiVersions?.length && !host.apiVersions.includes(version.requires.api)) return `Needs widget API ${version.requires.api}`;
  const min = version.requires.min_widgetboard;
  if (min && host.version && /^\d+\.\d+\.\d+$/.test(host.version) && compareSemver(host.version, min) < 0) return `Needs WidgetBoard ${min} or newer`;
  return "";
}

// "Show what is being allowed, then ask": the permission part of an install / update dialog.
export function permissionBody({ name, version, author, network, added, details }) {
  return [
    h("div", {}, h("strong", {}, name), ` ${version} by ${author}`),
    network.length
      ? h("div", {},
          h("div", {}, added && added.length < network.length ? "This version will be able to send requests to these hosts (new ones marked):" : "This widget will be able to send requests to:"),
          h("div", { class: "chips", style: { marginTop: "8px" } }, network.map((host) =>
            h("span", { class: `chip chip-net${added?.includes(host) ? " badge-accent" : ""}` }, added?.includes(host) ? `${host}  \u00b7 new` : host))))
      : h("div", {}, "This widget does not ask for any network access."),
    h("div", { class: "note" }, "Widgets are code written by other people. They run in a restricted frame and cannot reach your admin session, but WidgetBoard cannot check what a widget does with the data it fetches from the hosts you allow."),
    details?.length ? h("div", { class: "flash flash-error" }, details.map((d) => h("div", {}, d))) : null,
  ];
}

export const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
