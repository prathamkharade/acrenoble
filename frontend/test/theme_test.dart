import 'dart:math' as math;

import 'package:app/app/theme/app_theme.dart';
import 'package:app/app/theme/brand_colors.g.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

/// WCAG 2.x contrast ratio.
double contrast(Color a, Color b) {
  double lum(Color c) {
    double ch(double v) => v <= 0.03928 ? v / 12.92 : math.pow((v + 0.055) / 1.055, 2.4).toDouble();
    return 0.2126 * ch(c.r) + 0.7152 * ch(c.g) + 0.0722 * ch(c.b);
  }

  final (l1, l2) = (lum(a), lum(b));
  return (math.max(l1, l2) + 0.05) / (math.min(l1, l2) + 0.05);
}

void main() {
  // RULES.md §14: AA (4.5:1) minimum everywhere, AAA (7:1) for body text.
  test('light theme meets contrast targets', () {
    final s = AppTheme.light().colorScheme;
    expect(contrast(s.onSurface, s.surface), greaterThanOrEqualTo(7), reason: 'body text AAA');
    expect(contrast(s.onPrimary, s.primary), greaterThanOrEqualTo(4.5), reason: 'button text');
    expect(contrast(s.onSecondary, s.secondary), greaterThanOrEqualTo(4.5), reason: 'saffron takes dark text');
    expect(contrast(s.onError, s.error), greaterThanOrEqualTo(4.5));
    expect(contrast(s.primary, s.surface), greaterThanOrEqualTo(4.5), reason: 'green links/labels on paper');
    for (final c in [BrandColors.ok, BrandColors.warn, BrandColors.danger, BrandColors.info]) {
      expect(contrast(c, Colors.white), greaterThanOrEqualTo(4.5), reason: 'status colour $c on white');
      expect(contrast(c, BrandColors.surface), greaterThanOrEqualTo(4.5), reason: 'status colour $c on paper');
    }
  });

  test('dark theme meets contrast targets', () {
    final t = AppTheme.dark();
    final s = t.colorScheme;
    expect(contrast(s.onSurface, s.surface), greaterThanOrEqualTo(7));
    expect(contrast(s.onPrimary, s.primary), greaterThanOrEqualTo(4.5));
    final st = t.extension<StatusColors>()!;
    for (final c in [st.ok, st.warn, st.danger, st.info]) {
      expect(contrast(c, s.surface), greaterThanOrEqualTo(4.5), reason: 'status colour $c on dark surface');
    }
  });

  test('readability tokens', () {
    final t = AppTheme.light().textTheme;
    expect(t.bodyMedium!.fontSize, greaterThanOrEqualTo(16));
    expect(t.bodyLarge!.fontSize, greaterThanOrEqualTo(16));
    expect(Tokens.touch, greaterThanOrEqualTo(48));
    expect(Tokens.fieldAction, greaterThanOrEqualTo(56));
    expect(AppTheme.light().textTheme.bodyMedium!.fontFamily, AppTheme.fontFamily);
  });
}
