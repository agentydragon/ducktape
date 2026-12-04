const pendingKey = "plaid-link-pending";
let webConfig = { transaction_days: 730, max_transaction_days: 730 };
// The institution drives everything: pick it, ask Plaid what it offers, request that. Requesting a
// product an institution does not support fails the whole Link, so a fixed product set chosen
// before knowing the bank was the one thing guaranteed to break on some of them.
let selectedInstitution = null;
let searchSeq = 0;

const statusEl = document.getElementById("status");

function setStatus(message, { error = false } = {}) {
  statusEl.textContent = message || "";
  statusEl.classList.toggle("error", Boolean(message) && error);
}
function escapeHtml(value) {
  return String(value || "").replace(
    /[&<>"']/g,
    (char) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[char]
  );
}
function pills(products) {
  if (!products || products.length === 0) return '<span class="muted">none recorded</span>';
  return `<div class="pill-row">${products.map((product) => `<span class="pill">${escapeHtml(product)}</span>`).join("")}</div>`;
}
// Rendered only when there is something to add, and labelled with what that is. A fixed
// "Add scopes" button silently degraded into a plain re-auth when nothing was missing, and never
// said which products consenting would actually grant.
function addProductsButton(link) {
  const addable = link.addable_products;
  if (!addable || addable.length === 0) return "";
  return `<button class="secondary" data-action="update" data-addable="${escapeHtml(addable.join(","))}">Add ${escapeHtml(addable.join(" + "))}</button>`;
}
function selectedProducts() {
  return Array.from(document.querySelectorAll("#products input:checked")).map((input) => input.value);
}
function historySummary(link) {
  const hasTransactions =
    (link.products_requested || []).includes("transactions") ||
    (link.products_authorized || []).includes("transactions");
  if (!hasTransactions) return '<span class="muted">No transaction history requested.</span>';
  const requested =
    link.transaction_days_requested === null || link.transaction_days_requested === undefined
      ? "Requested: unknown"
      : `Requested: ${escapeHtml(link.transaction_days_requested)} days`;
  const count = Number(link.synced_transaction_count || 0).toLocaleString();
  if (link.observed_transaction_history_days === null || link.observed_transaction_history_days === undefined) {
    return `${requested}<div class="meta muted">Observed: no synced transactions yet</div>`;
  }
  const dates =
    link.earliest_transaction_date && link.latest_transaction_date
      ? `, ${escapeHtml(link.earliest_transaction_date)} to ${escapeHtml(link.latest_transaction_date)}`
      : "";
  return `${requested}<div class="meta muted">Observed: ${escapeHtml(link.observed_transaction_history_days)} days${dates}, ${count} transactions</div>`;
}
async function apiFetch(url, options) {
  const response = await fetch(url, options);
  if (response.status === 401) {
    window.location.assign("/auth/login");
    throw new Error("Your Plaid Link session expired. Redirecting to sign in.");
  }
  const contentType = response.headers.get("content-type") || "";
  const body = contentType.includes("application/json") ? await response.json() : await response.text();
  if (!response.ok) {
    throw new Error(apiErrorMessage(body, response));
  }
  return body;
}
function apiErrorMessage(body, response) {
  const detail = body && typeof body === "object" && "detail" in body ? body.detail : body;
  if (detail && typeof detail === "object") {
    const bits = [];
    if (detail.error_code) bits.push(detail.error_code);
    if (detail.error_message) bits.push(detail.error_message);
    if (detail.request_id) bits.push(`request ${detail.request_id}`);
    if (bits.length) return bits.join(": ");
    return JSON.stringify(detail);
  }
  return String(detail || `${response.status} ${response.statusText}`);
}
async function withStatus(message, work) {
  setStatus(message);
  document.querySelectorAll("button").forEach((button) => {
    button.disabled = true;
  });
  try {
    const result = await work();
    return result;
  } catch (error) {
    setStatus(error.message || String(error), { error: true });
    throw error;
  } finally {
    document.querySelectorAll("button").forEach((button) => {
      button.disabled = false;
    });
    // Connect's disabled state is derived, not a spinner: blanket re-enabling would arm it with no
    // institution chosen or no product checked, and submitting then dereferences a null selection.
    // Same for a row whose sync is still in flight -- re-arming it just buys a 409.
    setFormEnabled();
    document.querySelectorAll('#links button[data-action="sync"]').forEach((sync) => {
      sync.disabled = sync.textContent.trim() !== "Sync data";
    });
  }
}
async function loadConfig() {
  webConfig = await apiFetch("/api/config");
  const input = document.getElementById("transaction-days");
  input.max = String(webConfig.max_transaction_days);
  input.value = String(webConfig.transaction_days);
  renderProductChecks();
  setFormEnabled();
}

async function searchInstitutions(query) {
  const seq = ++searchSeq;
  const results = await apiFetch(`/api/institutions?q=${encodeURIComponent(query)}`);
  // Keystrokes race; a slow earlier request must not overwrite a newer result set.
  if (seq !== searchSeq) return;
  const box = document.getElementById("institution-results");
  box.innerHTML = results
    .map(
      (i) => `<button type="button" data-institution="${escapeHtml(i.institution_id)}">${escapeHtml(i.name)}</button>`
    )
    .join("");
  box.classList.toggle("hidden", results.length === 0);
}

// The checkbox set never changes -- only which entries are available. A control that disappears
// reads as "this app forgot about liabilities"; one that is present and greyed reads as "this bank
// does not offer it", which is the true statement.
function renderProductChecks() {
  document.getElementById("products").innerHTML = (webConfig.products || [])
    .map(
      (product) =>
        `<label class="check"><input type="checkbox" value="${escapeHtml(product)}" checked /><span>${escapeHtml(product)}</span></label>`
    )
    .join("");
}

function applyInstitutionSupport(supported) {
  // `supported === null` means no institution is chosen: nothing is known to be unavailable, so
  // everything is offered again.
  document.querySelectorAll("#products input").forEach((input) => {
    const available = supported === null || supported.includes(input.value);
    input.disabled = !available;
    input.checked = available;
  });
}

async function selectInstitution(institutionId) {
  document.getElementById("institution-results").classList.add("hidden");
  const detail = await apiFetch(`/api/institutions/${encodeURIComponent(institutionId)}`);
  selectedInstitution = detail;
  document.getElementById("institution").value = detail.name;
  applyInstitutionSupport(detail.syncable_products);
  const hint = document.getElementById("institution-hint");
  // Two things this sentence has to get right. "Also offered but not synced here" read as either
  // "not synced by this institution" or "not synced by this app" — opposite claims. And it is
  // about products this app does not *request*, not data it lacks: `balance` and
  // `transactions_refresh` are on-demand re-pull products, while balances and transactions are
  // already mirrored from /accounts/get and /transactions/sync.
  if (detail.syncable_products.length === 0) {
    hint.textContent = `${detail.name} offers no Plaid product this app knows how to sync.`;
  } else if (detail.unsupported_products.length > 0) {
    hint.textContent = `${detail.name} also offers Plaid products this app does not request: ${detail.unsupported_products.join(", ")}.`;
  } else {
    hint.textContent = "";
  }
  setFormEnabled();
  // withStatus leaves its in-progress message up unless the work replaces it, so without this the
  // form sits under "Loading institution products..." forever after a successful load.
  setStatus(`Selected ${detail.name}.`);
}

function setFormEnabled() {
  const products = selectedProducts();
  document.getElementById("connect").disabled = selectedInstitution === null || products.length === 0;
  document.getElementById("transaction-days-wrap").classList.toggle("hidden", !products.includes("transactions"));
}

async function refreshLinks() {
  const links = await apiFetch("/api/links");
  const tbody = document.getElementById("links");
  tbody.innerHTML = "";
  if (links.length === 0) {
    tbody.innerHTML = '<tr role="row"><td role="cell" class="empty" colspan="4">No active Plaid links.</td></tr>';
    return;
  }
  for (const link of links) {
    const tr = document.createElement("tr");
    tr.setAttribute("role", "row");
    tr.dataset.item = link.item_id;
    if (link.institution_id) tr.dataset.institution = link.institution_id;
    tr.innerHTML = `
      <td role="cell">
        <div class="name">${escapeHtml(link.label || link.institution_name || link.item_id)}</div>
        <div class="muted">${escapeHtml(link.institution_name || "")}</div>
        <div class="meta muted">${escapeHtml(link.item_id)}</div>
        <div class="meta">Status: ${escapeHtml(link.status)}</div>
      </td>
      <td role="cell">
        <div>Requested ${pills(link.products_requested)}</div>
        <div class="meta">${historySummary(link)}</div>
        <div class="meta muted">Authorized ${pills(link.products_authorized)}</div>
        <div class="meta muted">Billed ${pills(link.products_billed)}</div>
      </td>
      <td role="cell">
        <span class="cell-label muted" aria-hidden="true">Sync</span>
        <div>${link.sync_running ? "sync in progress…" : escapeHtml(link.last_synced_at || "not synced yet")}</div>
        <div class="meta muted">Secret: ${escapeHtml(link.access_token_secret)}</div>
      </td>
      <td role="cell">
        <div class="actions">
          ${addProductsButton(link)}
          <button class="secondary" data-action="repair">Repair link</button>
          <button class="secondary" data-action="select_accounts">Manage shared accounts</button>
          <button class="secondary" data-action="sync" ${link.sync_running ? "disabled" : ""}>${
            link.sync_running ? "Syncing…" : "Sync data"
          }</button>
          <button class="danger" data-action="remove">Remove link</button>
        </div>
      </td>`;
    tbody.appendChild(tr);
  }
}
function displayTime(value) {
  return value ? new Date(value).toLocaleString() : "unknown";
}
function balanceValue(value, currency) {
  if (value === null || value === undefined) return "—";
  if (currency && /^[A-Z]{3}$/.test(currency))
    return new Intl.NumberFormat(undefined, { style: "currency", currency }).format(Number(value));
  return `${Number(value).toLocaleString()} ${currency || "currency unknown"}`;
}
function accountBalanceSummary(account, state) {
  if (!account.balance_captured_at) return '<span class="muted">No balance snapshot</span>';
  const currency = account.balance_iso_currency_code || account.iso_currency_code;
  const freshness = state === "detached" ? "Last stored snapshot; account detached" : "Captured from Plaid";
  return `
    <div>Current: ${escapeHtml(balanceValue(account.balance_current, currency))}</div>
    <div class="meta muted">Available: ${escapeHtml(balanceValue(account.balance_available, currency))} · Limit: ${escapeHtml(
      balanceValue(account.balance_limit, currency)
    )}</div>
    <div class="meta muted">${freshness} ${escapeHtml(displayTime(account.balance_captured_at))}</div>`;
}
function accountHistorySummary(account) {
  const parts = [];
  if (account.transaction_count) parts.push(`${Number(account.transaction_count).toLocaleString()} transactions`);
  if (account.investment_transaction_count)
    parts.push(`${Number(account.investment_transaction_count).toLocaleString()} investment transactions`);
  if (parts.length === 0) return '<span class="muted">No synced transaction history</span>';
  const dates =
    account.earliest_transaction_date && account.latest_transaction_date
      ? `${escapeHtml(account.earliest_transaction_date)} to ${escapeHtml(account.latest_transaction_date)}`
      : "date span unavailable";
  return `${parts.map(escapeHtml).join(" · ")}<div class="meta muted">${dates}</div>`;
}
function accountDeletionConfirmation(preview) {
  const account = preview.account;
  const accountType = account.subtype ? `${account.type} / ${account.subtype}` : account.type;
  const historyRange =
    preview.earliest_history_date && preview.latest_history_date
      ? `${preview.earliest_history_date} to ${preview.latest_history_date}`
      : "no transaction or investment transaction dates";
  const records = [
    `${Number(preview.transaction_records).toLocaleString()} transaction records, including removed records`,
    `${Number(preview.investment_transaction_records).toLocaleString()} investment transaction records`,
    `${Number(preview.balance_snapshot_records).toLocaleString()} balance snapshots`,
    `${Number(preview.holding_snapshot_records).toLocaleString()} holding snapshots`,
    `${Number(preview.liability_snapshot_records).toLocaleString()} liability snapshots`,
  ];
  return [
    `Delete locally mirrored data for ${account.name}${account.mask ? ` ···${account.mask}` : ""} (${accountType})?`,
    `Account ID: ${account.account_id}\nItem ID: ${preview.item_id}`,
    `This removes 1 account record and:\n${records.join("\n")}\nHistory date range: ${historyRange}.`,
    "The Item, access-token Secret, shared investment security reference rows, and audit records stay. Retained API audit payloads may include multiple accounts, so this is not complete erasure.",
    "A later Plaid sync can import this account again if Plaid returns it.",
  ].join("\n\n");
}
function itemSyncSummary(item) {
  const syncAt = item.latest_sync_finished_at || item.latest_sync_started_at;
  if (item.latest_sync_status === "running") return `Latest sync in progress since ${escapeHtml(displayTime(syncAt))}`;
  if (item.latest_sync_status === "failed") return `Latest sync failed at ${escapeHtml(displayTime(syncAt))}`;
  if (item.latest_sync_status === "succeeded") return `Latest sync succeeded at ${escapeHtml(displayTime(syncAt))}`;
  return "Latest sync status unknown; no sync run recorded";
}
async function refreshInventory() {
  const items = await apiFetch("/api/account-inventory");
  const tbody = document.getElementById("account-inventory");
  tbody.innerHTML = "";
  if (items.length === 0) {
    tbody.innerHTML = '<tr role="row"><td role="cell" class="empty" colspan="5">No linked Items.</td></tr>';
    return;
  }
  for (const item of items) {
    const listing = item.accounts_observed_at
      ? `Last complete account listing: ${escapeHtml(displayTime(item.accounts_observed_at))}`
      : "Membership unknown; no complete account listing recorded";
    const successfulSync = item.last_successful_sync_at
      ? `Last successful sync: ${escapeHtml(displayTime(item.last_successful_sync_at))}`
      : "Last successful sync: none recorded";
    const header = document.createElement("tr");
    header.setAttribute("role", "row");
    header.className = "inventory-item";
    header.innerHTML = `
      <td role="cell" colspan="5">
        <div class="name">${escapeHtml(item.label || item.institution_name || item.item_id)}</div>
        <div class="meta muted">${escapeHtml(item.institution_name || "Institution unknown")} · Item: ${escapeHtml(
          item.item_id
        )} · Link status: ${escapeHtml(item.status)}</div>
        <div class="meta">${listing} · ${itemSyncSummary(item)} · ${successfulSync}</div>
      </td>`;
    tbody.appendChild(header);
    if (item.accounts.length === 0) {
      const empty = document.createElement("tr");
      empty.setAttribute("role", "row");
      const message = item.accounts_observed_at
        ? `Plaid returned no accounts in the last complete listing at ${displayTime(item.accounts_observed_at)}.`
        : "No account rows are recorded; membership is unknown until a complete listing succeeds.";
      empty.innerHTML = `<td role="cell" class="empty" colspan="5">${escapeHtml(message)}</td>`;
      tbody.appendChild(empty);
      continue;
    }
    for (const account of item.accounts) {
      const membership = !item.accounts_observed_at ? "unknown" : account.detached_at ? "detached" : "current";
      const state = membership === "detached" ? "Detached" : membership === "current" ? "Current" : "Unknown";
      const stateDetail =
        membership === "detached" && account.detached_at
          ? `Detached at ${displayTime(account.detached_at)}`
          : membership === "unknown"
            ? "Membership not yet confirmed"
            : "Present in last complete listing";
      const row = document.createElement("tr");
      row.setAttribute("role", "row");
      row.dataset.item = item.item_id;
      row.dataset.account = account.account_id;
      row.innerHTML = `
        <td role="cell">
          <div class="name">${escapeHtml(account.name)}${account.mask ? ` ···${escapeHtml(account.mask)}` : ""}</div>
          ${account.official_name ? `<div class="meta muted">${escapeHtml(account.official_name)}</div>` : ""}
          <div class="meta muted">${escapeHtml(account.type)}${account.subtype ? ` / ${escapeHtml(account.subtype)}` : ""}</div>
          <div class="meta muted">Account: ${escapeHtml(account.account_id)}</div>
        </td>
        <td role="cell">
          <div>${state}</div>
          <div class="meta muted">${escapeHtml(stateDetail)}</div>
          <div class="meta muted">Last seen: ${escapeHtml(displayTime(account.last_seen_at))}</div>
        </td>
        <td role="cell">${accountBalanceSummary(account, membership)}</td>
        <td role="cell">${accountHistorySummary(account)}</td>
        <td role="cell">${
          membership === "detached"
            ? '<button type="button" class="danger" data-action="delete-account-data">Delete local data</button>'
            : `<span class="muted">${membership === "current" ? "Available after detachment" : "Unavailable until membership is confirmed"}</span>`
        }</td>`;
      tbody.appendChild(row);
    }
  }
}
async function refreshData() {
  await Promise.all([refreshLinks(), refreshInventory()]);
}
async function exchangePublicToken(public_token, metadata, pending) {
  try {
    await apiFetch("/api/exchange-public-token", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({
        public_token,
        products: pending.products,
        transaction_days_requested: pending.transaction_days_requested || null,
        label: pending.label,
        // Prefer what Link reports; fall back to the typeahead selection, which is what the token
        // was minted for.
        institution_id: metadata.institution?.institution_id || pending.institution_id || null,
        institution_name: metadata.institution?.name || pending.institution_name || null,
      }),
    });
    setStatus("Link connected and synced.");
  } catch (error) {
    // The link row is persisted before the post-link sync runs, so a sync
    // failure still leaves a usable link — surface the error but keep the row.
    setStatus(`Link connected, but sync failed: ${error.message || error}`);
  } finally {
    sessionStorage.removeItem(pendingKey);
    await refreshData();
  }
}
async function completeUpdate(metadata, pending) {
  try {
    await apiFetch(`/api/links/${encodeURIComponent(pending.item_id)}/complete-update`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ products: pending.products, sync: true }),
    });
    setStatus(metadata?.institution?.name ? `Updated ${metadata.institution.name}.` : "Link updated and synced.");
  } catch (error) {
    setStatus(`Link updated, but sync failed: ${error.message || error}`);
  } finally {
    sessionStorage.removeItem(pendingKey);
    await refreshData();
  }
}
function openPlaid(pending, receivedRedirectUri) {
  const handler = Plaid.create({
    token: pending.link_token,
    receivedRedirectUri,
    onSuccess: async (public_token, metadata) => {
      if (pending.mode === "update") {
        await completeUpdate(metadata, pending);
      } else {
        await exchangePublicToken(public_token, metadata, pending);
      }
    },
    onExit: (error) => {
      if (error) setStatus(error.display_message || error.error_message || "Plaid Link exited with an error.");
    },
  });
  handler.open();
}
document.getElementById("links").addEventListener("click", async (event) => {
  const button = event.target.closest("button[data-action]");
  if (!button) return;
  const row = button.closest("tr[data-item]");
  const item = row?.dataset?.item;
  const action = button.dataset.action;
  if (!item || !action) return;
  if (action === "remove") {
    if (
      !window.confirm(
        "Remove this Plaid link, delete its access-token Secret, and delete its locally mirrored data and transaction history?"
      )
    )
      return;
    await withStatus("Removing link...", async () => {
      await apiFetch(`/api/links/${encodeURIComponent(item)}/remove`, { method: "POST" });
      await refreshData();
      setStatus("Link removed.");
    });
    return;
  }
  if (action === "sync") {
    await withStatus("Syncing link...", async () => {
      try {
        const result = await apiFetch(`/api/links/${encodeURIComponent(item)}/sync`, { method: "POST" });
        setStatus(`Sync completed: ${result.run_id}`);
      } finally {
        await refreshData();
      }
    });
    return;
  }
  // The button carries exactly the products it named, so consenting grants what the label said.
  const body =
    action === "update" ? { reason: "add_scope", products: button.dataset.addable.split(",") } : { reason: action };
  const status = {
    repair: "Opening Plaid repair flow...",
    select_accounts: "Select every account you want to share, including any you already share.",
    update: "Opening Plaid consent for the new products...",
  }[action];
  await withStatus(status, async () => {
    const token = await apiFetch(`/api/links/${encodeURIComponent(item)}/update-link-token`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(body),
    });
    const pending = {
      mode: "update",
      item_id: item,
      products: token.products,
      link_token: token.link_token,
    };
    sessionStorage.setItem(pendingKey, JSON.stringify(pending));
    openPlaid(pending);
  });
});
document.getElementById("account-inventory").addEventListener("click", async (event) => {
  const button = event.target.closest('button[data-action="delete-account-data"]');
  if (!button) return;
  const row = button.closest("tr[data-item][data-account]");
  if (!row) return;
  const { item, account } = row.dataset;
  await withStatus("Preparing account deletion preview...", async () => {
    try {
      const preview = await apiFetch(
        `/api/links/${encodeURIComponent(item)}/accounts/${encodeURIComponent(account)}/deletion-preview`
      );
      if (!window.confirm(accountDeletionConfirmation(preview))) {
        setStatus("Account data was not deleted.");
        return;
      }
      await apiFetch(
        `/api/links/${encodeURIComponent(item)}/accounts/${encodeURIComponent(account)}/delete-local-data`,
        {
          method: "POST",
          headers: { "content-type": "application/json" },
          body: JSON.stringify(preview),
        }
      );
      setStatus(`Deleted locally mirrored data for ${preview.account.name}.`);
    } finally {
      await refreshData();
    }
  });
});
document.getElementById("products").addEventListener("change", setFormEnabled);
document.getElementById("institution-results").addEventListener("click", async (event) => {
  const button = event.target.closest("button[data-institution]");
  if (button) await withStatus("Loading institution products...", () => selectInstitution(button.dataset.institution));
});
document.getElementById("institution").addEventListener("input", async (event) => {
  // Typing after a selection invalidates it; the availability shown belongs to the old institution.
  selectedInstitution = null;
  applyInstitutionSupport(null);
  document.getElementById("institution-hint").textContent = "";
  setFormEnabled();
  const query = event.target.value.trim();
  if (query.length < 2) {
    document.getElementById("institution-results").classList.add("hidden");
    return;
  }
  await searchInstitutions(query);
});
document.getElementById("link-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  await withStatus("Creating Plaid Link session...", async () => {
    const label = document.getElementById("label").value || null;
    const selected_products = selectedProducts();
    const transaction_days_requested = selected_products.includes("transactions")
      ? Number(document.getElementById("transaction-days").value)
      : null;
    const token = await apiFetch("/api/link-token", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ products: selected_products, transaction_days_requested }),
    });
    const pending = {
      mode: "new",
      products: token.products,
      institution_id: selectedInstitution.institution_id,
      institution_name: selectedInstitution.name,
      transaction_days_requested: token.transaction_days_requested,
      label,
      link_token: token.link_token,
    };
    sessionStorage.setItem(pendingKey, JSON.stringify(pending));
    openPlaid(pending);
  });
});
async function init() {
  await loadConfig();
  await refreshData();
  const pending = JSON.parse(sessionStorage.getItem(pendingKey) || "null");
  if (pending && new URLSearchParams(window.location.search).has("oauth_state_id")) {
    setStatus("Completing Plaid redirect...");
    openPlaid(pending, window.location.href);
  }
}
init().catch((error) => setStatus(error.message || String(error)));
