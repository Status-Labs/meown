//! The AI agents dialog: a workspace's agents, and a form to create or change one.

use leptos::ev;
use leptos::html;
use leptos::prelude::*;
use leptos::task::spawn_local;

use crate::api::{self, Agent};
use crate::dialogs::{close, show_err, ErrorLine, Modal};
use crate::state::AppState;
use crate::Avatar;

/// Each kind of agent and the providers it works with; the server checks them too.
const KINDS: [(&str, &str, &[&str]); 3] = [
    ("opencode", "OpenCode", &["openrouter", "anthropic", "openai"]),
    ("claude", "Claude Code", &["anthropic"]),
    ("codex", "Codex", &["openai"]),
];
const LIMITS: [(u32, &str); 5] = [(15, "15 minutes"), (60, "1 hour"), (180, "3 hours"), (480, "8 hours"), (720, "12 hours")];

fn kind_name(kind: &str) -> &str {
    KINDS.iter().find(|k| k.0 == kind).map_or(kind, |k| k.1)
}

/// A provider's name, what its model names look like, and where its keys come from.
fn provider(p: &str) -> (&'static str, &'static str, &'static str) {
    match p {
        "anthropic" => ("Anthropic", "claude-sonnet-5-6", "platform.claude.com"),
        "openai" => ("OpenAI", "Model ID", "platform.openai.com"),
        _ => ("OpenRouter", "maker/model, from openrouter.ai/models", "openrouter.ai"),
    }
}

#[component]
pub fn Agents(ws: i64) -> impl IntoView {
    let state = expect_context::<AppState>();
    let list = RwSignal::new(None::<api::Agents>);
    let err = RwSignal::new(None::<String>);
    // The form, when open: for a new agent (None) or one to change.
    let form = RwSignal::new(None::<Option<Agent>>);
    let sessions = RwSignal::new(None::<api::OpenKnowSettings>);
    let show_sessions = RwSignal::new(false);
    let owner = state.workspaces.with_untracked(|w| w.iter().any(|w| w.id == ws && w.role == "owner"));
    let load = move || {
        let Some(token) = state.token() else { return };
        let t = token.clone();
        spawn_local(async move {
            match api::agents(&t, ws).await {
                Ok(a) => list.set(Some(a)),
                Err(e) => show_err(state, err, e),
            }
        });
        if owner {
            spawn_local(async move {
                match api::openknow(&token, ws).await {
                    Ok(s) => sessions.set(Some(s)),
                    Err(e) => show_err(state, err, e),
                }
            });
        }
    };
    load();
    let message = move |username: String| {
        let Some(token) = state.token() else { return };
        spawn_local(async move {
            match api::open_dm(&token, &username).await {
                Ok(c) => {
                    let id = c.id;
                    state.upsert_conv(c);
                    state.select(id);
                    close(state);
                }
                Err(e) => show_err(state, err, e),
            }
        });
    };
    let done = Callback::new(move |()| {
        form.set(None);
        show_sessions.set(false);
        load();
    });

    move || if show_sessions.get() {
        let now = sessions.get_untracked().and_then(|s| s.openknow.map(|o| (o, s.updating)));
        view! { <OpenKnowForm ws now done/> }.into_any()
    } else { match form.get() {
        Some(agent) => {
            let connected = sessions.with_untracked(|s| s.as_ref().is_some_and(|s| s.openknow.is_some()));
            view! { <AgentForm ws agent connected done/> }.into_any()
        }
        None => view! {
            <Modal title="AI agents">
                <div class="stack">
                    <p class="muted">"Agents do work you describe in a message: research, writing, code. Message one, or mention it in a channel it's in. Say \u{201c}stop\u{201d} to stop it."</p>
                    {move || list.get().map(|l| {
                        let (enabled, none_removed) = (l.enabled, l.removed.is_empty());
                        view! {
                            <ul class="people">
                                {l.agents.into_iter().map(|a| {
                                    let user = api::User { id: a.id, username: a.username.clone(), display_name: a.display_name.clone(), avatar: a.avatar.clone(), bot: true };
                                    let username = a.username.clone();
                                    let about = format!("@{} · {} · {}", a.username, kind_name(&a.agent), a.model) + if a.openknow { " · saved to OpenKnow" } else { "" };
                                    let name = a.display_name.clone();
                                    view! {
                                        <li>
                                            <Avatar user small=true/>
                                            <div class="grow" title=about.clone()><div class="name">{name}</div><span class="muted small">{about.clone()}</span></div>
                                            {owner.then(|| view! { <button class="link" on:click=move |_| form.set(Some(Some(a.clone())))>"Edit"</button> })}
                                            <button class="ghost" on:click=move |_| message(username.clone())>"Message"</button>
                                        </li>
                                    }
                                }).collect_view()}
                            </ul>
                            {if !enabled {
                                view! { <p class="muted">"This server isn't set up to run agents yet."</p> }.into_any()
                            } else if owner {
                                view! { <button class="primary" on:click=move |_| form.set(Some(None))>"New agent"</button> }.into_any()
                            } else {
                                view! { <p class="muted">"Workspace owners can add agents."</p> }.into_any()
                            }}
                            <details class="removed" hidden=none_removed>
                                <summary>"Removed agents"</summary>
                                {l.removed.into_iter().map(|a| {
                                    let on = String::from(js_sys::Date::new(&a.removed_at.into()).to_date_string());
                                    let text = format!("{} (@{})\n{} · {}\nTasks: {}. Removed {} by {}", a.display_name, a.username, kind_name(&a.agent), a.model, a.tasks, on, a.removed_by);
                                    view! { <p class="muted small">{text}</p> }
                                }).collect_view()}
                            </details>
                        }
                    })}
                    {move || sessions.get().map(|s| view! {
                        <button class="ghost" on:click=move |_| show_sessions.set(true)>
                            {if s.openknow.is_some() { "OpenKnow: who can read sessions" } else { "Save sessions to OpenKnow" }}
                        </button>
                    })}
                    <ErrorLine err/>
                </div>
            </Modal>
        }.into_any(),
    }}
}

/// Connects the workspace to OpenKnow, and sets who can read its agents' sessions there.
#[component]
fn OpenKnowForm(ws: i64, now: Option<(api::OpenKnow, u32)>, done: Callback<()>) -> impl IntoView {
    let state = expect_context::<AppState>();
    let err = RwSignal::new(None::<String>);
    let sure = RwSignal::new(false);
    let form = NodeRef::<html::Form>::new();
    let connected = now.is_some();
    let updating = now.as_ref().map_or(0, |n| n.1);
    let old = now.map(|n| n.0);
    let team = old.as_ref().is_some_and(|o| o.team);
    let (url, readers, key) = old.map_or_else(|| (String::new(), String::new(), "okt_…".into()),
        |o| (o.url, o.readers.join("\n"), format!("Keep the token of {} (…{})", o.account, o.token_hint)));
    let submit = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let (Some(token), Some(form)) = (state.token(), form.get_untracked()) else { return };
        let Ok(data) = web_sys::FormData::new_with_form(&form) else { return };
        let text = |name: &str| data.get(name).as_string().unwrap_or_default();
        let list = text("readers");
        let body = serde_json::json!({
            "url": text("url"), "token": text("token"), "team": data.has("team"),
            "readers": list.split([',', ' ', '\n', '\r']).filter(|r| !r.is_empty()).collect::<Vec<_>>(),
        });
        err.set(None);
        spawn_local(async move {
            match api::save_openknow(&token, ws, &body).await {
                Ok(_) => done.run(()),
                Err(e) => show_err(state, err, e),
            }
        });
    };
    let remove = move |_| {
        let Some(token) = state.token() else { return };
        if !sure.get_untracked() {
            sure.set(true);
            return;
        }
        spawn_local(async move {
            match api::delete_openknow(&token, ws).await {
                Ok(()) => done.run(()),
                Err(e) => show_err(state, err, e),
            }
        });
    };
    view! {
        <Modal title="Sessions on OpenKnow">
            <form class="stack" node_ref=form on:submit=submit autocomplete="off">
                <p class="muted small">"Saves what agents were asked, thought and did, for the agents you turn it on for. That includes tasks from direct messages and private channels."</p>
                {field("OpenKnow address", input("url", "500", "https://openknow.example.com".into(), url))}
                {field("A bot's token", view! { <input name="token" type="password" autocomplete="new-password" placeholder=key /> }.into_any())}
                {field("Who can read them: email addresses, one on each line", view! {
                    <textarea name="readers" rows="4" placeholder="ann@example.com">{readers}</textarea>
                }.into_any())}
                <label class="check"><input type="checkbox" name="team" checked=team /><span>"Everyone on the OpenKnow team"</span></label>
                <p class="muted small">"Changes also apply to sessions saved earlier."</p>
                {(updating > 0).then(|| view! { <p class="muted small">{format!("Still updating the readers of {updating} saved sessions.")}</p> })}
                <ErrorLine err/>
                <div class="actions">
                    <button class="primary">{if connected { "Save" } else { "Connect" }}</button>
                    {connected.then(|| view! {
                        <button type="button" class="danger-link" title="Saved sessions stay on OpenKnow, with their readers" on:click=remove>
                            {move || if sure.get() { "Really disconnect? Saved sessions stay" } else { "Disconnect" }}
                        </button>
                    })}
                    <button type="button" class="link" on:click=move |_| done.run(())>"Cancel"</button>
                </div>
            </form>
        </Modal>
    }
}

/// A labelled part of the form. Taking a built view keeps the bundle small.
pub fn field(label: &'static str, control: AnyView) -> AnyView {
    view! { <label class="field">{label}{control}</label> }.into_any()
}

pub fn input(name: &'static str, max: &'static str, placeholder: String, value: String) -> AnyView {
    view! { <input name=name maxlength=max placeholder=placeholder value=value /> }.into_any()
}

pub fn select(name: &'static str, options: Vec<(String, String)>, selected: String, pick: impl Fn(String) + 'static) -> AnyView {
    select_box(name, options, selected, Box::new(pick))
}

fn select_box(name: &'static str, options: Vec<(String, String)>, selected: String, pick: Box<dyn Fn(String)>) -> AnyView {
    let options = options.into_iter()
        .map(|(v, label)| {
            let on = v == selected;
            view! { <option value=v selected=on>{label}</option> }.into_any()
        })
        .collect::<Vec<_>>();
    view! { <select name=name on:change=move |e| pick(event_target_value(&e))>{options}</select> }.into_any()
}

#[component]
fn AgentForm(ws: i64, agent: Option<Agent>, connected: bool, done: Callback<()>) -> impl IntoView {
    let state = expect_context::<AppState>();
    let old = agent;
    let id = old.as_ref().map(|a| a.id);
    let saves = old.as_ref().is_some_and(|a| a.openknow);
    let get = |f: fn(&Agent) -> &String| old.as_ref().map(|a| f(a).clone()).unwrap_or_default();
    let kind = RwSignal::new(old.as_ref().map_or("opencode".into(), |a| a.agent.clone()));
    let prov = RwSignal::new(old.as_ref().map_or("openrouter".into(), |a| a.provider.clone()));
    let limit = old.as_ref().map_or(60, |a| a.time_limit_minutes);
    let (old_prov, old_model, hint) = (get(|a| &a.provider), get(|a| &a.model), get(|a| &a.key_hint));
    let err = RwSignal::new(None::<String>);
    let busy = RwSignal::new(false);
    let sure = RwSignal::new(false);
    let form = NodeRef::<html::Form>::new();
    let (name, username, instructions) = (get(|a| &a.display_name), get(|a| &a.username), get(|a| &a.instructions));

    let channels: Vec<AnyView> = state.channels(ws).into_iter()
        .filter(|c| !c.members.iter().any(|m| Some(m.id) == id))
        .map(|c| view! {
            <label class="check"><input type="checkbox" name="channel" value=c.id.to_string() /><span>{crate::channel_label(&c)}</span></label>
        }.into_any())
        .collect();
    // One row for each connection, with a number to tell them apart as rows come and go.
    let rows = RwSignal::new(old.as_ref().map(|a| a.connections.clone()).unwrap_or_default().into_iter().map(Some).enumerate().collect::<Vec<_>>());
    let next = StoredValue::new(100);
    let connection = move |(n, c): (usize, Option<api::Connection>)| {
        let (name, url, key) = c.map_or_else(|| (String::new(), String::new(), "Token".into()), |c| {
            let key = if c.token_hint.is_empty() { "Keep as it is".into() } else { format!("Keep the token (…{})", c.token_hint) };
            (c.name, c.url, key)
        });
        view! {
            <div class="connection">
                {input("conn_name", "32", "Name, like shyup".into(), name)}
                {input("conn_url", "500", "https://shyup.dev/mcp".into(), url)}
                <input name="conn_token" type="password" autocomplete="new-password" placeholder=key />
                <button type="button" class="icon i-close" title="Remove connection" on:click=move |_| rows.update(|r| r.retain(|x| x.0 != n))></button>
            </div>
        }.into_any()
    };
    let submit = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let (Some(token), Some(form)) = (state.token(), form.get_untracked()) else { return };
        let Ok(data) = web_sys::FormData::new_with_form(&form) else { return };
        let text = |name: &str| data.get(name).as_string().unwrap_or_default();
        let all = |name: &str| data.get_all(name).iter().map(|v| v.as_string().unwrap_or_default()).collect::<Vec<_>>();
        let (names, urls, tokens) = (all("conn_name"), all("conn_url"), all("conn_token"));
        let connections: Vec<_> = (0..names.len()).filter(|&i| !names[i].is_empty() || !urls[i].is_empty())
            .map(|i| serde_json::json!({ "name": names[i], "url": urls[i], "token": tokens[i] })).collect();
        let body = serde_json::json!({
            "connections": connections, "openknow": data.has("openknow"),
            "username": text("username"), "display_name": text("name"), "agent": text("agent"), "provider": text("provider"),
            "model": text("model"), "instructions": text("instructions"), "api_key": text("key"),
            "time_limit_minutes": text("limit").parse::<u32>().unwrap_or(60),
        });
        let join: Vec<i64> = data.get_all("channel").iter().filter_map(|v| v.as_string()?.parse().ok()).collect();
        busy.set(true);
        err.set(None);
        spawn_local(async move {
            match api::save_agent(&token, ws, id, &body).await {
                Ok(a) => {
                    for c in join {
                        if let Ok(c) = api::add_channel_member(&token, c, &a.username).await {
                            state.upsert_conv(c);
                        }
                    }
                    done.run(());
                }
                Err(e) => {
                    show_err(state, err, e);
                    busy.set(false);
                }
            }
        });
    };
    let remove = move |_| {
        let (Some(token), Some(id)) = (state.token(), id) else { return };
        if !sure.get_untracked() {
            sure.set(true);
            return;
        }
        spawn_local(async move {
            match api::delete_agent(&token, id).await {
                Ok(()) => done.run(()),
                Err(e) => show_err(state, err, e),
            }
        });
    };
    // What depends on the chosen agent and provider: providers, model and key.
    let model_and_key = move || {
        let p = prov.get();
        let (_, model, site) = provider(&p);
        let same = p == old_prov; // a key and model only work with their own provider
        let key = if same { format!("Keep the current key (…{hint})") } else { format!("From {site}") };
        view! {
            {field("Model", input("model", "100", model.into(), if same { old_model.clone() } else { String::new() }))}
            {field("API key", view! { <input name="key" type="password" autocomplete="new-password" placeholder=key /> }.into_any())}
        }.into_any()
    };
    let providers = move || {
        let ps = KINDS.iter().find(|k| k.0 == kind.get()).map_or(&[][..], |k| k.2);
        if !ps.contains(&prov.get_untracked().as_str()) {
            prov.set(ps[0].into());
        }
        select("provider", ps.iter().map(|p| (p.to_string(), provider(p).0.to_string())).collect(), prov.get_untracked(), move |p| prov.set(p))
    };
    let title = if id.is_some() { format!("Edit @{username}") } else { "New agent".into() };

    view! {
        <Modal title>
            <form class="stack" node_ref=form on:submit=submit autocomplete="off">
                <div class="pair">
                    {field("Name", input("name", "64", "Research helper".into(), name))}
                    {id.is_none().then(|| field("Username", input("username", "32", "research".into(), String::new())))}
                </div>
                <div class="pair">
                    {field("Agent", select("agent", KINDS.map(|k| (k.0.to_string(), k.1.to_string())).into(), kind.get_untracked(), move |k| kind.set(k)))}
                    {field("Provider", providers.into_any())}
                </div>
                {model_and_key.into_any()}
                <p class="muted small">"The provider bills this key for every task any member gives the agent, so set a spending limit on it there. A Claude or ChatGPT subscription won't work here."</p>
                {field("Instructions (optional)", view! {
                    <textarea name="instructions" rows="3" maxlength="8000" placeholder="What it's for, and how it should answer">{instructions}</textarea>
                }.into_any())}
                <div class="field">"Connected apps (optional)"
                    <For each=move || rows.get() key=|r| r.0 children=connection/>
                    <button type="button" class="ghost" on:click=move |_| {
                        next.update_value(|n| *n += 1);
                        rows.update(|r| r.push((next.get_value(), None)));
                    }>"Connect an app"</button>
                    <span class="muted small">"For apps with an MCP server, like Shyup. Everyone who can give this agent tasks can use the app through it."</span>
                </div>
                {field("Stop a task after", select("limit", LIMITS.map(|l| (l.0.to_string(), l.1.to_string())).into(), limit.to_string(), |_| ()))}
                {connected.then(|| view! {
                    <label class="check"><input type="checkbox" name="openknow" checked=saves /><span>"Save its sessions to OpenKnow, direct messages too"</span></label>
                }.into_any())}
                {(!channels.is_empty()).then(|| view! {
                    <div class="field">"Add to channels"
                        <div class="checklist">{channels}</div>
                        <span class="muted small">"When it's given a task, it's sent the last 20 messages there."</span>
                    </div>
                }.into_any())}
                <ErrorLine err/>
                <div class="actions">
                    <button class="primary" disabled=move || busy.get()>{if id.is_some() { "Save" } else { "Create agent" }}</button>
                    {id.map(|_| view! {
                        <button type="button" class="danger-link" on:click=remove>{move || if sure.get() { "Really remove?" } else { "Remove agent" }}</button>
                    }.into_any())}
                    <button type="button" class="link" on:click=move |_| done.run(())>"Cancel"</button>
                </div>
            </form>
        </Modal>
    }
}

/// Under an agent's progress message: a button to stop it, and what it's doing step by step.
#[component]
pub fn Work(conv: i64, id: i64, start: api::Work) -> impl IntoView {
    let state = expect_context::<AppState>();
    let task = start.task_id;
    // Guests can't watch or stop agents.
    let guest = state.convs.with_untracked(|cs| cs.iter().find(|c| c.id == conv).and_then(|c| c.workspace_id))
        .is_some_and(|w| state.workspaces.with_untracked(|ws| ws.iter().any(|x| x.id == w && x.role == "guest")));
    if guest {
        return ().into_any();
    }
    let open = RwSignal::new(start.active());
    let work = Memo::new(move |_| {
        state.messages.with(|all| all.get(&conv)?.iter().find(|u| u.id == Some(id)).and_then(|u| u.work.clone())).unwrap_or(start.clone())
    });
    // After a reload, it's known to be working once the server has said so.
    let active = Memo::new(move |_| work.with(api::Work::active));
    Effect::new(move |_| if active.get() { open.set(true) });
    Effect::new(move |_| if open.get() { state.load_steps(task) });
    let seqs = move || state.steps.with(|all| all.get(&task).map(|l| l.keys().copied().collect::<Vec<_>>()).unwrap_or_default());
    view! {
        <div class="work">
            <div class="work-bar">
                <button class="stop" hidden=move || !work.with(api::Work::active) disabled=move || work.with(|w| w.stopping)
                    on:click=move |_| state.stop_agent(task)>{move || if work.with(|w| w.stopping) { "Stopping…" } else { "Stop" }}</button>
                <button class="link small" aria-expanded=move || open.get().to_string() on:click=move |_| open.update(|o| *o = !*o)>
                    {move || if open.get() { "Hide steps" } else { "Show steps" }}
                </button>
                {move || work.with(|w| match w.session.as_str() {
                    "saved" => view! { <a class="small" href=w.session_url.clone() target="_blank" rel="noopener noreferrer">"On OpenKnow"</a> }.into_any(),
                    "failed" => view! { <span class="muted small">{format!("Not saved to OpenKnow: {}", w.session_error)}</span> }.into_any(),
                    _ => ().into_any(),
                })}
            </div>
            <Show when=move || open.get()>
                <div class="steps"><div>
                    <p class="muted small" hidden=move || !seqs().is_empty()>
                        {move || if work.with(api::Work::active) { "Nothing yet." } else { "No steps were recorded." }}
                    </p>
                    <For each=seqs key=|s| *s let:seq><StepRow task seq/></For>
                </div></div>
            </Show>
        </div>
    }.into_any()
}

#[component]
fn StepRow(task: i64, seq: i32) -> impl IntoView {
    let state = expect_context::<AppState>();
    let step = Memo::new(move |_| state.steps.with(|all| all.get(&task)?.get(&seq).cloned()));
    let part = move |f: fn(&api::Step) -> &String| step.with(|s| s.as_ref().map(|s| f(s).clone()).unwrap_or_default());
    let kind = step.with_untracked(|s| s.as_ref().map(|s| s.kind.clone()).unwrap_or_default());
    if kind != "tool" {
        return view! {
            <div class="step" class:thought=kind == "thought">
                {(kind == "thought").then(|| view! { <span class="step-kind">"Thinking"</span> })}
                <div class="text">{move || part(|s| &s.output).trim().to_string()}</div>
            </div>
        }.into_any();
    }
    let mark = move || match part(|s| &s.status).as_str() {
        "completed" => "✓",
        "failed" => "✗",
        _ => "…",
    };
    view! {
        <details class="step tool" class:failed=move || part(|s| &s.status) == "failed">
            <summary>
                <span class="mark">{mark}</span>
                <span class="step-title">{move || {
                    let (title, input) = (part(|s| &s.title), part(|s| &s.input));
                    if title.is_empty() { input } else { title }
                }}</span>
            </summary>
            <pre hidden=move || part(|s| &s.input).is_empty()>{move || part(|s| &s.input)}</pre>
            <pre class="muted" hidden=move || part(|s| &s.output).is_empty()>{move || part(|s| &s.output)}</pre>
        </details>
    }.into_any()
}
