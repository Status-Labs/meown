package io.meown.ui

import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ColorScheme
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Shapes
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontVariation
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.meown.res.Res
import io.meown.res.geist
import io.meown.res.geist_mono
import org.jetbrains.compose.resources.Font

/**
 * The Status Labs theme tokens, as in the block at the top of web/style.css.
 * Change them there first, then here. Use these, never raw colors.
 */
@Immutable
data class Tokens(
    val background: Color,
    val surface: Color,
    val foreground: Color,
    val muted: Color,
    val subtle: Color,
    val border: Color,
    val borderStrong: Color,
    /** Dots, highlights, active markers; never text. */
    val brand: Color,
    val brandForeground: Color,
    val destructive: Color,
)

val DarkTokens = Tokens(
    background = Color(0xFF0A0A0A),
    surface = Color(0xFF111111),
    foreground = Color(0xFFEDEDED),
    muted = Color(0xFFA1A1A1),
    subtle = Color(0xFF1F1F1F),
    border = Color(0xFF262626),
    borderStrong = Color(0xFF767676),
    brand = Color(0xFF3355FF),
    brandForeground = Color(0xFFFFFFFF),
    destructive = Color(0xFFFF6B6B),
)

val LightTokens = DarkTokens.copy(
    background = Color(0xFFF5F5F5),
    surface = Color(0xFFFFFFFF),
    foreground = Color(0xFF0A0A0A),
    muted = Color(0xFF5C5C5C),
    subtle = Color(0xFFEBEBEB),
    border = Color(0xFFE0E0E0),
    destructive = Color(0xFFC62828),
)

val LocalTokens = staticCompositionLocalOf { DarkTokens }

/** The theme tokens in effect. */
val tokens: Tokens @Composable get() = LocalTokens.current

@Composable
private fun geist(): FontFamily = FontFamily(
    listOf(FontWeight.Normal, FontWeight.Medium, FontWeight.SemiBold).map { w ->
        Font(Res.font.geist, weight = w, variationSettings = FontVariation.Settings(FontVariation.weight(w.weight)))
    },
)

@Composable
private fun geistMono(): FontFamily = FontFamily(
    Font(Res.font.geist_mono, weight = FontWeight.Normal, variationSettings = FontVariation.Settings(FontVariation.weight(400))),
    Font(Res.font.geist_mono, weight = FontWeight.Medium, variationSettings = FontVariation.Settings(FontVariation.weight(500))),
)

@Immutable
data class Fonts(val sans: FontFamily, val mono: FontFamily)

val LocalFonts = staticCompositionLocalOf { Fonts(FontFamily.Default, FontFamily.Monospace) }

/** Small mono text: times, counts and status, like `.when` and `.status` on the web. */
@Composable
fun monoSmall(): TextStyle = TextStyle(fontFamily = LocalFonts.current.mono, fontSize = 11.sp, color = tokens.muted)

private fun colorScheme(t: Tokens, dark: Boolean): ColorScheme {
    val base = if (dark) darkColorScheme() else lightColorScheme()
    return base.copy(
        primary = t.foreground,
        onPrimary = t.background,
        secondary = t.muted,
        onSecondary = t.background,
        tertiary = t.brand,
        onTertiary = t.brandForeground,
        background = t.background,
        onBackground = t.foreground,
        surface = t.background,
        onSurface = t.foreground,
        surfaceVariant = t.subtle,
        onSurfaceVariant = t.muted,
        surfaceContainerLowest = t.background,
        surfaceContainerLow = t.surface,
        surfaceContainer = t.surface,
        surfaceContainerHigh = t.surface,
        surfaceContainerHighest = t.subtle,
        outline = t.borderStrong,
        outlineVariant = t.border,
        error = t.destructive,
        onError = t.background,
        scrim = Color.Black.copy(alpha = .5f),
    )
}

@Composable
fun MeownTheme(dark: Boolean = true, content: @Composable () -> Unit) {
    val t = if (dark) DarkTokens else LightTokens
    val sans = geist()
    val fonts = Fonts(sans, geistMono())
    val body = TextStyle(fontFamily = sans, fontSize = 15.sp, lineHeight = 21.sp)
    val typography = Typography().let { d ->
        Typography(
            displayLarge = d.displayLarge.copy(fontFamily = sans),
            displayMedium = d.displayMedium.copy(fontFamily = sans),
            displaySmall = d.displaySmall.copy(fontFamily = sans),
            headlineLarge = d.headlineLarge.copy(fontFamily = sans, fontWeight = FontWeight.SemiBold),
            headlineMedium = d.headlineMedium.copy(fontFamily = sans, fontWeight = FontWeight.SemiBold),
            headlineSmall = d.headlineSmall.copy(fontFamily = sans, fontWeight = FontWeight.SemiBold),
            titleLarge = d.titleLarge.copy(fontFamily = sans, fontWeight = FontWeight.SemiBold, fontSize = 18.sp),
            titleMedium = d.titleMedium.copy(fontFamily = sans, fontWeight = FontWeight.Medium),
            titleSmall = d.titleSmall.copy(fontFamily = sans, fontWeight = FontWeight.Medium),
            bodyLarge = body,
            bodyMedium = body.copy(fontSize = 14.sp, lineHeight = 20.sp),
            bodySmall = body.copy(fontSize = 13.sp, lineHeight = 18.sp),
            labelLarge = d.labelLarge.copy(fontFamily = sans, fontWeight = FontWeight.Medium),
            labelMedium = d.labelMedium.copy(fontFamily = sans),
            labelSmall = d.labelSmall.copy(fontFamily = fonts.mono),
        )
    }
    // --radius: 0. Sheets keep square corners too.
    val square = RoundedCornerShape(0.dp)
    CompositionLocalProvider(LocalTokens provides t, LocalFonts provides fonts) {
        MaterialTheme(
            colorScheme = colorScheme(t, dark),
            typography = typography,
            shapes = Shapes(extraSmall = square, small = square, medium = square, large = square, extraLarge = square),
        ) {
            CompositionLocalProvider(LocalContentColor provides t.foreground, content = content)
        }
    }
}
