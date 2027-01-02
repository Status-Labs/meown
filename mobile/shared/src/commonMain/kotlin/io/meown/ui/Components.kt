package io.meown.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.foundation.text.input.KeyboardActionHandler
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.material3.OutlinedSecureTextField
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.TextFieldColors
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import coil3.compose.AsyncImage
import io.meown.api.User

/** A round avatar: the user's photo, or their initial (`.avatar` on the web). */
@Composable
fun Avatar(user: User?, url: String?, size: Dp = 36.dp, online: Boolean = false) {
    Box(Modifier.size(size)) {
        Box(
            Modifier.size(size).clip(CircleShape).background(tokens.subtle).border(1.dp, tokens.border, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                (user?.name ?: "?").take(1).uppercase(),
                style = monoSmall().copy(fontSize = (size.value * .4f).sp, color = tokens.foreground, fontWeight = FontWeight.Medium),
            )
            if (url != null) {
                AsyncImage(url, contentDescription = null, contentScale = ContentScale.Crop, modifier = Modifier.size(size).clip(CircleShape))
            }
        }
        if (online) {
            Box(
                Modifier.align(Alignment.BottomEnd).size(size / 3.5f).clip(CircleShape)
                    .background(tokens.background).padding(2.dp).clip(CircleShape).background(tokens.brand),
            )
        }
    }
}

/** The unread count (`.badge`): brand background, square. */
@Composable
fun Badge(count: Int) {
    Box(
        Modifier.defaultMinSize(minWidth = 18.dp, minHeight = 18.dp).background(tokens.brand).padding(horizontal = 5.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            if (count > 99) "99+" else count.toString(),
            style = monoSmall().copy(color = tokens.brandForeground, fontWeight = FontWeight.SemiBold),
        )
    }
}

/** A small tag next to a name, like BOT. */
@Composable
fun Tag(text: String) {
    Box(Modifier.background(tokens.brand).padding(horizontal = 4.dp, vertical = 1.dp)) {
        Text(text, style = monoSmall().copy(fontSize = 10.sp, color = tokens.brandForeground, fontWeight = FontWeight.Medium))
    }
}

@Composable
private fun fieldColors(): TextFieldColors = OutlinedTextFieldDefaults.colors(
    focusedBorderColor = tokens.foreground,
    unfocusedBorderColor = tokens.borderStrong,
    focusedLabelColor = tokens.foreground,
    unfocusedLabelColor = tokens.muted,
    cursorColor = tokens.foreground,
    focusedContainerColor = tokens.surface,
    unfocusedContainerColor = tokens.surface,
)

/** A one-line text input with a label; `secret` hides what's typed (passwords). */
@Composable
fun Field(
    state: TextFieldState,
    label: String,
    modifier: Modifier = Modifier,
    placeholder: String? = null,
    keyboard: KeyboardOptions = KeyboardOptions.Default,
    onAction: KeyboardActionHandler? = null,
    secret: Boolean = false,
) {
    val placeholderText: (@Composable () -> Unit)? = placeholder?.let { { Text(it, color = tokens.muted) } }
    if (secret) {
        OutlinedSecureTextField(
            state = state,
            label = { Text(label) },
            placeholder = placeholderText,
            keyboardOptions = keyboard,
            onKeyboardAction = onAction,
            shape = RectangleShape,
            colors = fieldColors(),
            modifier = modifier,
        )
    } else {
        OutlinedTextField(
            state = state,
            label = { Text(label) },
            placeholder = placeholderText,
            lineLimits = TextFieldLineLimits.SingleLine,
            keyboardOptions = keyboard,
            onKeyboardAction = onAction,
            shape = RectangleShape,
            colors = fieldColors(),
            modifier = modifier,
        )
    }
}

/** The primary button: foreground on background, square. */
@Composable
fun PrimaryButton(text: String, onClick: () -> Unit, modifier: Modifier = Modifier, enabled: Boolean = true) {
    Button(
        onClick = onClick,
        enabled = enabled,
        shape = RectangleShape,
        colors = ButtonDefaults.buttonColors(
            containerColor = tokens.foreground,
            contentColor = tokens.background,
            disabledContainerColor = tokens.subtle,
            disabledContentColor = tokens.muted,
        ),
        modifier = modifier.defaultMinSize(minHeight = 48.dp),
    ) { Text(text, fontWeight = FontWeight.Medium) }
}
