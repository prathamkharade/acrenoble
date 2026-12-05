import 'package:cupertino_ui/cupertino_ui.dart' show CupertinoPageTransitionsBuilder;
import 'package:material_ui/material_ui.dart';

import 'brand_colors.g.dart';

/// THE place to restyle the app (docs/app/RULES.md §14). Colours come from
/// brand.yaml via `task brand` (brand_colors.g.dart); sizes from [Tokens].
/// Optimised for sunlight: light theme by default, high contrast, 16 sp body
/// text, 48 dp touch targets (56 dp for primary field actions).
/// Every widget reads from Theme/Tokens — never hard-code colours or sizes.
class AppTheme {
  AppTheme._();

  static const fontFamily = 'NotoSans';
  static const fontFallback = ['NotoSansDevanagari']; // Hindi and other Devanagari text

  static ThemeData light() => _build(
        ColorScheme.fromSeed(
          seedColor: BrandColors.primary,
          primary: BrandColors.primary,
          onPrimary: Colors.white,
          secondary: BrandColors.secondary,
          onSecondary: BrandColors.onSurface, // saffron takes dark text only
          tertiary: BrandColors.tertiary,
          onTertiary: Colors.white,
          surface: BrandColors.surface,
          onSurface: BrandColors.onSurface,
          error: BrandColors.danger,
          onError: Colors.white,
        ),
        StatusColors.light,
      );

  static ThemeData dark() => _build(
        ColorScheme.fromSeed(seedColor: BrandColors.primary, brightness: Brightness.dark),
        StatusColors.dark,
      );

  static ThemeData _build(ColorScheme scheme, StatusColors status) {
    final radius = BorderRadius.circular(Tokens.radius);
    final base = ThemeData(useMaterial3: true, colorScheme: scheme, fontFamily: fontFamily, fontFamilyFallback: fontFallback);
    final text = base.textTheme.copyWith(
      bodyLarge: base.textTheme.bodyLarge?.copyWith(fontSize: 17, height: 1.45),
      bodyMedium: base.textTheme.bodyMedium?.copyWith(fontSize: Tokens.bodyMin, height: 1.45),
      bodySmall: base.textTheme.bodySmall?.copyWith(fontSize: 14, height: 1.4),
      labelLarge: base.textTheme.labelLarge?.copyWith(fontSize: Tokens.bodyMin, fontWeight: FontWeight.w600),
    );
    return base.copyWith(
      textTheme: text,
      extensions: [status],
      visualDensity: VisualDensity.standard,
      materialTapTargetSize: MaterialTapTargetSize.padded, // ≥48dp targets (WCAG 2.5.8)
      scaffoldBackgroundColor: scheme.surface,
      appBarTheme: AppBarTheme(centerTitle: false, backgroundColor: scheme.surface, scrolledUnderElevation: 1),
      inputDecorationTheme: InputDecorationTheme(
        filled: true,
        fillColor: scheme.surfaceContainerHighest.withValues(alpha: .5),
        border: OutlineInputBorder(borderRadius: radius, borderSide: BorderSide(color: scheme.outline)),
        enabledBorder: OutlineInputBorder(borderRadius: radius, borderSide: BorderSide(color: scheme.outline)),
        focusedBorder: OutlineInputBorder(borderRadius: radius, borderSide: BorderSide(color: scheme.primary, width: 2)),
        errorBorder: OutlineInputBorder(borderRadius: radius, borderSide: BorderSide(color: scheme.error)),
        contentPadding: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.md),
      ),
      filledButtonTheme: FilledButtonThemeData(
        style: FilledButton.styleFrom(
          minimumSize: const Size(64, Tokens.fieldAction),
          shape: RoundedRectangleBorder(borderRadius: radius),
          textStyle: text.labelLarge,
        ),
      ),
      outlinedButtonTheme: OutlinedButtonThemeData(
        style: OutlinedButton.styleFrom(minimumSize: const Size(64, Tokens.fieldAction), shape: RoundedRectangleBorder(borderRadius: radius)),
      ),
      textButtonTheme: TextButtonThemeData(style: TextButton.styleFrom(minimumSize: const Size(48, Tokens.touch))),
      floatingActionButtonTheme: FloatingActionButtonThemeData(backgroundColor: scheme.primary, foregroundColor: scheme.onPrimary),
      navigationBarTheme: NavigationBarThemeData(indicatorColor: scheme.primaryContainer),
      cardTheme: CardThemeData(elevation: 0, shape: RoundedRectangleBorder(borderRadius: radius), color: scheme.surfaceContainerLow),
      listTileTheme: ListTileThemeData(shape: RoundedRectangleBorder(borderRadius: radius), minVerticalPadding: Tokens.sm),
      snackBarTheme: const SnackBarThemeData(behavior: SnackBarBehavior.floating),
      pageTransitionsTheme: const PageTransitionsTheme(builders: {
        TargetPlatform.android: FadeForwardsPageTransitionsBuilder(),
        TargetPlatform.iOS: CupertinoPageTransitionsBuilder(),
      }),
    );
  }

  /// Key figures (kg, ₹, counts): large, tabular so columns of numbers line up.
  static TextStyle keyNumber(BuildContext context, {double size = 24}) =>
      Theme.of(context).textTheme.headlineSmall!.copyWith(
        fontSize: size,
        fontWeight: FontWeight.w600,
        fontFeatures: const [FontFeature.tabularFigures()],
      );
}

/// Status colours (ok/warn/danger/info). Always pair with an icon and a label, never colour alone.
@immutable
class StatusColors extends ThemeExtension<StatusColors> {
  const StatusColors({required this.ok, required this.warn, required this.danger, required this.info});
  final Color ok, warn, danger, info;

  static const light = StatusColors(ok: BrandColors.ok, warn: BrandColors.warn, danger: BrandColors.danger, info: BrandColors.info);
  static const dark = StatusColors(ok: Color(0xFF81C784), warn: Color(0xFFFFB74D), danger: Color(0xFFF2B8B5), info: Color(0xFF90CAF9));

  static StatusColors of(BuildContext context) => Theme.of(context).extension<StatusColors>() ?? light;

  @override
  StatusColors copyWith({Color? ok, Color? warn, Color? danger, Color? info}) =>
      StatusColors(ok: ok ?? this.ok, warn: warn ?? this.warn, danger: danger ?? this.danger, info: info ?? this.info);

  @override
  StatusColors lerp(StatusColors? other, double t) => other == null
      ? this
      : StatusColors(
          ok: Color.lerp(ok, other.ok, t)!,
          warn: Color.lerp(warn, other.warn, t)!,
          danger: Color.lerp(danger, other.danger, t)!,
          info: Color.lerp(info, other.info, t)!,
        );
}

/// Design tokens: spacing scale (4pt grid), radius, touch sizes, breakpoints, durations.
class Tokens {
  Tokens._();
  static const double xs = 4, sm = 8, md = 16, lg = 24, xl = 32, xxl = 48;
  static const double radius = 14;
  static const double touch = 48, fieldAction = 56; // minimum touch target · primary field actions
  static const double bodyMin = 16; // body text never smaller (sunlight readability)
  static const double maxContentWidth = 720; // readable line length on desktop
  static const double compact = 600, expanded = 1200; // Material 3 window size classes
  static const fast = Duration(milliseconds: 150), normal = Duration(milliseconds: 250);
}
