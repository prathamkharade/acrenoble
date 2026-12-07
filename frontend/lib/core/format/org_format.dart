import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:intl/intl.dart';

import '../network/api_client.dart';

/// The org's effective display settings (country defaults + owner overrides),
/// served by GET /v1/org as `format`. Format every amount, date and area with it;
/// never hard-code ₹, dd/MM or acres.
class OrgFormat {
  const OrgFormat({
    this.currency = 'INR',
    this.currencySymbol = '₹',
    this.locale = 'en_IN',
    this.dateFormat = 'dd/MM/yyyy',
    this.timeFormat = 12,
    this.weekStart = 1,
    this.areaUnit = 'acre',
    this.weightUnit = 'kg',
    this.volumeUnit = 'l',
    this.taxName = '',
    this.country = 'IN',
  });

  final String currency, currencySymbol, locale, dateFormat, areaUnit, weightUnit, volumeUnit, taxName;

  /// The org's country (`/v1/org` country_code): picks the units and lookups that apply.
  final String country;
  final int timeFormat, weekStart;

  factory OrgFormat.fromJson(Map<String, dynamic> j) => OrgFormat(
        currency: j['currency'] as String? ?? 'INR',
        currencySymbol: j['currency_symbol'] as String? ?? '',
        locale: j['locale'] as String? ?? 'en_IN',
        dateFormat: j['date_format'] as String? ?? 'dd/MM/yyyy',
        timeFormat: j['time_format'] as int? ?? 12,
        weekStart: j['week_start'] as int? ?? 1,
        areaUnit: j['area_unit'] as String? ?? 'acre',
        weightUnit: j['weight_unit'] as String? ?? 'kg',
        volumeUnit: j['volume_unit'] as String? ?? 'l',
        taxName: j['tax_name'] as String? ?? '',
        country: j['country_code'] as String? ?? 'IN',
      );

  /// [uiLocale] is the app language (en/hi); grouping follows the country locale (en_IN → 1,00,000).
  String money(num amount, {String? uiLocale, int decimals = 2}) => NumberFormat.currency(
        locale: _numberLocale(uiLocale),
        symbol: currencySymbol.isEmpty ? '$currency ' : currencySymbol,
        decimalDigits: decimals,
      ).format(amount);

  String number(num value, {String? uiLocale, int maxDecimals = 2}) =>
      (NumberFormat.decimalPattern(_numberLocale(uiLocale))..maximumFractionDigits = maxDecimals).format(value);

  String date(DateTime d) => DateFormat(dateFormat).format(d.toLocal());

  String time(DateTime d) => DateFormat(timeFormat == 24 ? 'HH:mm' : 'h:mm a').format(d.toLocal());

  String dateTime(DateTime d) => '${date(d)} ${time(d)}';

  /// Converts m² (the base unit every area is stored in) to the org's area unit.
  /// [toBase] is the unit's factor from /v1/ref/units (m² per unit).
  String area(num m2, double toBase, {String? uiLocale, String? unitLabel}) =>
      '${number(m2 / toBase, uiLocale: uiLocale)} ${unitLabel ?? areaUnit}';

  String _numberLocale(String? uiLocale) {
    final country = locale.contains('_') ? locale.split('_').last : '';
    final lang = uiLocale ?? locale.split('_').first;
    final l = country.isEmpty ? lang : '${lang}_$country';
    return NumberFormat.localeExists(l) ? l : (NumberFormat.localeExists(lang) ? lang : 'en');
  }
}

/// Loaded once after sign-in (members only; platform admins have no org) and
/// refreshed when settings change via [OrgFormatController.reload].
class OrgFormatController extends AsyncNotifier<OrgFormat> {
  @override
  Future<OrgFormat> build() async {
    final r = await ref.read(dioProvider).get<Map<String, dynamic>>('/v1/org');
    return OrgFormat.fromJson({...(r.data!['format'] as Map).cast<String, dynamic>(), 'country_code': r.data!['country_code']});
  }

  Future<void> reload() async {
    state = const AsyncLoading();
    state = await AsyncValue.guard(build);
  }
}

final orgFormatProvider = AsyncNotifierProvider<OrgFormatController, OrgFormat>(OrgFormatController.new);
