package io.meown.ui

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.platform.UriHandler
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.LifecycleResumeEffect
import coil3.compose.AsyncImage
import io.meown.api.Attachment
import io.meown.api.Conversation
import io.meown.api.Message
import io.meown.state.AppStore
import io.meown.state.ChatMessage
import io.meown.state.SendStatus
import io.meown.state.UiState
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.drop
import kotlinx.datetime.LocalDate

private val QUICK_REACTIONS = listOf("👍", "❤️", "😂", "🎉", "😮", "🐱")

/** Rows of the message list, newest first (the list is drawn bottom-up). */
private sealed interface Row {
    val key: String

    data class Msg(val m: ChatMessage, val head: Boolean) : Row {
        override val key get() = m.key
    }

    data class Day(val date: LocalDate) : Row {
        override val key get() = "day-$date"
    }
}

/** Groups messages like the web client: a header when the author changes or 5 minutes pass, and a line between days. */
private fun rows(messages: List<ChatMessage>): List<Row> {
    val out = ArrayList<Row>(messages.size + 8)
    var prev: ChatMessage? = null
    var prevDay: LocalDate? = null
    for (m in messages) {
        val t = localTime(m.message.created_at)
        val day = t?.date
        if (day != null && day != prevDay) {
            out += Row.Day(day)
            prevDay = day
            prev = null
        }
        val p = prev
        val pt = p?.let { localTime(it.message.created_at) }
        val gap = if (t != null && pt != null) {
            (t.hour * 60 + t.minute) - (pt.hour * 60 + pt.minute)
        } else Int.MAX_VALUE
        val head = p == null || p.message.author_id != m.message.author_id || gap > 5 || m.message.reply_to != null
        out += Row.Msg(m, head)
        prev = m
    }
    return out.asReversed()
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ChatScreen(store: AppStore, state: UiState, convId: Long, back: () -> Unit) {
    val conv = state.conversation(convId)
    // A task's discussion shows its task above it, loaded if its board isn't.
    val project = conv?.takeIf { it.kind == "task" }?.let(state::projectOf)
    val task = state.taskOf(convId)
    LaunchedEffect(convId, project?.id) {
        val number = conv?.name?.substringAfter('-')?.toLongOrNull()
        if (project != null && task == null && number != null) store.openTask(project.id, number)
    }
    val thread = state.threads[convId]
    val me = state.me

    // On screen (and the app in front): new messages here count as read.
    LifecycleResumeEffect(convId) {
        store.setActive(convId)
        onPauseOrDispose { store.setActive(null) }
    }

    val draft = rememberSaveable(convId, saver = TextFieldState.Saver) { TextFieldState() }
    var replyTo by remember(convId) { mutableStateOf<Message?>(null) }
    var editing by remember(convId) { mutableStateOf<Message?>(null) }
    var actionsFor by remember { mutableStateOf<ChatMessage?>(null) }
    val list = rememberLazyListState()
    val rows = remember(thread?.messages) { rows(thread?.messages.orEmpty()) }

    // Newest at index 0; load older ones when the top comes near.
    LaunchedEffect(list, convId) {
        snapshotFlow { list.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: 0 }
            .distinctUntilChanged()
            .collect { last -> if (last >= rows.size - 10) store.loadOlder(convId) }
    }
    // Stay at the bottom as messages arrive, if we were there.
    LaunchedEffect(rows.firstOrNull()?.key) {
        if (list.firstVisibleItemIndex <= 1) list.animateScrollToItem(0)
    }

    // Tell the others when we type (not while editing).
    LaunchedEffect(draft, convId) {
        snapshotFlow { draft.text.toString() }.drop(1).collect { if (it.isNotBlank() && editing == null) store.typing(convId) }
    }

    Scaffold(
        containerColor = tokens.background,
        topBar = {
            TopAppBar(
                navigationIcon = { IconButton(onClick = back) { Text("←", fontSize = 22.sp) } },
                title = { ChatTitle(store, state, conv) },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = tokens.background, titleContentColor = tokens.foreground),
            )
        },
    ) { pad ->
        Column(Modifier.padding(pad).fillMaxSize().imePadding()) {
            HorizontalDivider(color = tokens.border)
            task?.let { TaskHeader(store, state, it) }
            Box(Modifier.weight(1f).fillMaxWidth()) {
                when {
                    thread?.error != null && thread.messages.isEmpty() -> Column(
                        Modifier.align(Alignment.Center),
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Text(thread.error, color = tokens.muted)
                        TextButton(onClick = { store.setActive(convId) }) { Text("Try again") }
                    }
                    thread == null || !thread.loaded -> CircularProgressIndicator(
                        Modifier.align(Alignment.Center).size(24.dp), color = tokens.muted, strokeWidth = 2.dp,
                    )
                    rows.isEmpty() -> Text(
                        "No messages yet. Say hi!", color = tokens.muted, modifier = Modifier.align(Alignment.Center),
                    )
                    else -> MessageList(store, state, conv, rows, list, thread.loadingOlder) { actionsFor = it }
                }
            }
            TypingLine(state, conv)
            Composer(
                draft = draft,
                replyTo = replyTo?.let { r -> "Replying to ${conv?.user(r.author_id)?.name ?: "message"}" }
                    ?: editing?.let { "Editing" },
                cancel = {
                    if (editing != null) draft.clearText()
                    replyTo = null
                    editing = null
                },
                send = {
                    val e = editing
                    val text = draft.text.toString()
                    if (e != null) store.edit(e.id, text) else store.send(convId, text, replyTo)
                    draft.clearText()
                    replyTo = null
                    editing = null
                },
            )
        }
    }

    actionsFor?.let { cm ->
        val m = cm.message
        ModalBottomSheet(onDismissRequest = { actionsFor = null }, containerColor = tokens.surface, shape = RectangleShape) {
            MessageActions(
                m = cm,
                mine = m.author_id == me,
                dismiss = { actionsFor = null },
                react = { store.toggleReaction(m, it) },
                reply = { replyTo = m; editing = null },
                edit = { editing = m; replyTo = null; draft.setTextAndPlaceCursorAtEnd(m.body) },
                delete = { store.delete(convId, m.id) },
                retry = { store.retry(convId, cm.key) },
                discard = { store.discard(convId, cm.key) },
            )
        }
    }
}

@Composable
private fun ChatTitle(store: AppStore, state: UiState, conv: Conversation?) {
    if (conv == null) return
    val me = state.me
    val peer = conv.peer(me)
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        if (peer != null) Avatar(peer, peer.avatar?.let(store::avatarUrl), size = 32.dp, online = peer.id in state.online)
        Column {
            Text(conv.title(me), style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            val sub = when {
                peer != null -> if (peer.id in state.online) "online" else "@${peer.username}"
                conv.kind == "task" -> listOfNotNull(state.projectOf(conv)?.name, "${conv.members.size} following").joinToString(" · ")
                conv.isChannel -> "${conv.members.size} members" +
                    (state.workspaces.firstOrNull { it.id == conv.workspace_id }?.let { " · ${it.name}" } ?: "")
                else -> "${conv.members.size} people"
            }
            Text(sub, style = monoSmall())
        }
    }
}

@Composable
private fun MessageList(
    store: AppStore,
    state: UiState,
    conv: Conversation?,
    rows: List<Row>,
    list: LazyListState,
    loadingOlder: Boolean,
    longPress: (ChatMessage) -> Unit,
) {
    LazyColumn(state = list, reverseLayout = true, modifier = Modifier.fillMaxSize()) {
        item { Spacer(Modifier.size(8.dp)) }
        items(rows.size, key = { rows[it].key }, contentType = { rows[it]::class }) { i ->
            when (val r = rows[i]) {
                is Row.Day -> DayLine(r.date)
                is Row.Msg -> MessageRow(store, state, conv, r.m, r.head, longPress)
            }
        }
        if (loadingOlder) item {
            Box(Modifier.fillMaxWidth().padding(12.dp), contentAlignment = Alignment.Center) {
                CircularProgressIndicator(Modifier.size(18.dp), color = tokens.muted, strokeWidth = 2.dp)
            }
        }
    }
}

@Composable
private fun DayLine(date: LocalDate) {
    Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp), verticalAlignment = Alignment.CenterVertically) {
        HorizontalDivider(Modifier.weight(1f), color = tokens.border)
        Text(dayLabel(date), style = monoSmall(), modifier = Modifier.padding(horizontal = 10.dp))
        HorizontalDivider(Modifier.weight(1f), color = tokens.border)
    }
}

@OptIn(ExperimentalFoundationApi::class, ExperimentalLayoutApi::class)
@Composable
private fun MessageRow(
    store: AppStore,
    state: UiState,
    conv: Conversation?,
    cm: ChatMessage,
    head: Boolean,
    longPress: (ChatMessage) -> Unit,
) {
    val m = cm.message
    val author = conv?.user(m.author_id) ?: state.session?.user?.takeIf { it.id == m.author_id }
    val uri = LocalUriHandler.current
    Row(
        Modifier
            .fillMaxWidth()
            .combinedClickable(onClick = { if (cm.status == SendStatus.Failed) longPress(cm) }, onLongClick = { longPress(cm) })
            .padding(start = 16.dp, end = 16.dp, top = if (head) 10.dp else 1.dp, bottom = 1.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (head) Avatar(author, author?.avatar?.let(store::avatarUrl), size = 36.dp) else Spacer(Modifier.width(36.dp))
        Column(Modifier.weight(1f)) {
            if (head) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(author?.name ?: "Someone", fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (author?.bot == true) Tag("BOT")
                    localTime(m.created_at)?.let { Text(clock(it), style = monoSmall()) }
                }
            }
            m.reply_to?.let { r ->
                Row(Modifier.padding(vertical = 2.dp)) {
                    Box(Modifier.width(2.dp).heightIn(min = 18.dp).background(tokens.borderStrong))
                    Text(
                        if (r.deleted) "Deleted message" else "${conv?.user(r.author_id)?.name ?: "Someone"}: ${r.body}",
                        color = tokens.muted,
                        style = MaterialTheme.typography.bodySmall,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.padding(start = 8.dp),
                    )
                }
            }
            if (m.body.isNotEmpty()) {
                Text(
                    m.body + if (m.edited_at != null) " (edited)" else "",
                    color = when (cm.status) {
                        SendStatus.Sent -> tokens.foreground
                        SendStatus.Sending -> tokens.muted
                        SendStatus.Failed -> tokens.destructive
                    },
                )
            }
            for (a in m.attachments) AttachmentView(store, a)
            m.preview?.let { p ->
                Column(
                    Modifier.padding(top = 4.dp).widthIn(max = 360.dp).border(1.dp, tokens.border)
                        .clickable { uri.openSafely(p.url) }.padding(10.dp),
                ) {
                    if (p.site.isNotEmpty()) Text(p.site, style = monoSmall())
                    if (p.title.isNotEmpty()) Text(p.title, fontWeight = FontWeight.Medium, maxLines = 2, overflow = TextOverflow.Ellipsis)
                    if (p.description.isNotEmpty()) {
                        Text(p.description, color = tokens.muted, style = MaterialTheme.typography.bodySmall, maxLines = 3, overflow = TextOverflow.Ellipsis)
                    }
                }
            }
            if (cm.status == SendStatus.Failed) {
                Text("Not sent. Tap for options.", color = tokens.destructive, style = MaterialTheme.typography.bodySmall)
            }
            m.work?.let { if (!state.isGuest(conv)) WorkPanel(store, state, it) }
            if (m.reactions.isNotEmpty()) {
                FlowRow(Modifier.padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(4.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    for (r in m.reactions) {
                        val mine = state.me in r.user_ids
                        Row(
                            Modifier
                                .border(1.dp, if (mine) tokens.foreground else tokens.border)
                                .background(if (mine) tokens.subtle else tokens.background)
                                .clickable { store.toggleReaction(m, r.emoji) }
                                .padding(horizontal = 6.dp, vertical = 2.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            Text(r.emoji, fontSize = 13.sp)
                            Text(r.user_ids.size.toString(), style = monoSmall().copy(color = tokens.foreground))
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun AttachmentView(store: AppStore, a: Attachment) {
    val uri = LocalUriHandler.current
    val url = store.fileUrl(a.url) ?: return
    if (a.isImage) {
        val ratio = (a.width ?: 1).toFloat() / (a.height ?: 1).coerceAtLeast(1)
        AsyncImage(
            model = store.fileUrl(a.thumb_url ?: a.url),
            contentDescription = a.name,
            contentScale = ContentScale.Crop,
            modifier = Modifier.padding(top = 4.dp).widthIn(max = 280.dp).heightIn(max = 320.dp)
                .aspectRatio(ratio.coerceIn(.5f, 2.5f)).background(tokens.subtle)
                .clickable { uri.openSafely(url) },
        )
    } else {
        Row(
            Modifier.padding(top = 4.dp).border(1.dp, tokens.border).clickable { uri.openSafely(url) }
                .padding(horizontal = 10.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("📎")
            Text(a.name, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.widthIn(max = 220.dp))
            Text(humanSize(a.size), style = monoSmall())
        }
    }
}

/** "1.2 MB" */
fun humanSize(n: Long): String = when {
    n < 1024 -> "$n B"
    n < 1024 * 1024 -> "${(n + 512) / 1024} KB"
    else -> {
        val tenths = (n * 10 + 524_288) / 1_048_576
        "${tenths / 10}.${tenths % 10} MB"
    }
}

@Composable
private fun TypingLine(state: UiState, conv: Conversation?) {
    val names = state.typing[conv?.id].orEmpty().keys.mapNotNull { conv?.user(it)?.name }
    val text = when (names.size) {
        0 -> ""
        1 -> "${names[0]} is typing…"
        2 -> "${names[0]} and ${names[1]} are typing…"
        else -> "Several people are typing…"
    }
    Text(text, style = monoSmall(), modifier = Modifier.padding(horizontal = 16.dp).heightIn(min = 16.dp))
}

@Composable
private fun Composer(draft: TextFieldState, replyTo: String?, cancel: () -> Unit, send: () -> Unit) {
    Column(Modifier.fillMaxWidth().navigationBarsPadding().padding(start = 12.dp, end = 12.dp, bottom = 8.dp, top = 2.dp)) {
        if (replyTo != null) {
            Row(Modifier.fillMaxWidth().padding(bottom = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                Text(replyTo, style = monoSmall(), modifier = Modifier.weight(1f))
                Text("Cancel", style = monoSmall().copy(color = tokens.foreground), modifier = Modifier.clickable(onClick = cancel).padding(6.dp))
            }
        }
        Row(verticalAlignment = Alignment.Bottom, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            BasicTextField(
                state = draft,
                textStyle = MaterialTheme.typography.bodyLarge.copy(color = tokens.foreground),
                cursorBrush = SolidColor(tokens.foreground),
                lineLimits = TextFieldLineLimits.MultiLine(maxHeightInLines = 6),
                modifier = Modifier.weight(1f).heightIn(min = 44.dp).border(1.dp, tokens.borderStrong).background(tokens.surface),
                decorator = { inner ->
                    Box(Modifier.padding(horizontal = 12.dp, vertical = 11.dp)) {
                        if (draft.text.isEmpty()) Text("Message", color = tokens.muted)
                        inner()
                    }
                },
            )
            val can = draft.text.isNotBlank()
            Box(
                Modifier.size(44.dp).background(if (can) tokens.foreground else tokens.subtle).clickable(enabled = can, onClick = send),
                contentAlignment = Alignment.Center,
            ) { Text("↑", color = if (can) tokens.background else tokens.muted, fontSize = 20.sp, fontWeight = FontWeight.SemiBold) }
        }
    }
}

@Composable
private fun MessageActions(
    m: ChatMessage,
    mine: Boolean,
    dismiss: () -> Unit,
    react: (String) -> Unit,
    reply: () -> Unit,
    edit: () -> Unit,
    delete: () -> Unit,
    retry: () -> Unit,
    discard: () -> Unit,
) {
    @Suppress("DEPRECATION")
    val clipboard = LocalClipboardManager.current
    fun act(f: () -> Unit) = { f(); dismiss() }
    Column(Modifier.fillMaxWidth().navigationBarsPadding().padding(bottom = 12.dp)) {
        if (m.status == SendStatus.Failed) {
            ActionItem("Try again", act(retry))
            ActionItem("Delete", act(discard), destructive = true)
            return@Column
        }
        if (m.status == SendStatus.Sending) {
            Text("Sending…", color = tokens.muted, modifier = Modifier.padding(16.dp))
            return@Column
        }
        Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp), horizontalArrangement = Arrangement.SpaceEvenly) {
            for (e in QUICK_REACTIONS) {
                Box(Modifier.size(48.dp).clip(RectangleShape).clickable(onClick = act { react(e) }), contentAlignment = Alignment.Center) {
                    Text(e, fontSize = 24.sp)
                }
            }
        }
        HorizontalDivider(color = tokens.border, modifier = Modifier.padding(vertical = 4.dp))
        ActionItem("Reply", act(reply))
        if (m.message.body.isNotEmpty()) ActionItem("Copy text", act { clipboard.setText(AnnotatedString(m.message.body)) })
        if (mine) {
            ActionItem("Edit", act(edit))
            ActionItem("Delete", act(delete), destructive = true)
        }
    }
}

@Composable
private fun ActionItem(text: String, onClick: () -> Unit, destructive: Boolean = false) {
    Text(
        text,
        color = if (destructive) tokens.destructive else tokens.foreground,
        modifier = Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 20.dp, vertical = 14.dp),
    )
}

/** Opens a link in the browser; a link the system can't open does nothing. */
private fun UriHandler.openSafely(url: String) {
    try {
        openUri(url)
    } catch (_: Exception) {
    }
}
