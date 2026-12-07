// Package meterkind is the one list of meter kinds (manual and sensor). Each kind names the permission
// module that gates its meters and readings (water, energy, weather, assets, sensors) and whether its
// readings are a running counter (rolled up as deltas) or a level (min/avg/max). The meters.kind CHECK
// in the migrations must list the same keys (migration 0014 holds the current list).
package meterkind

type Kind struct {
	Module     string
	Cumulative bool
}

var Kinds = map[string]Kind{
	"electricity": {"energy", true}, "water_flow": {"water", true}, "water_level": {"water", false}, "fuel": {"energy", true},
	"rain": {"weather", false}, "soil_moisture": {"water", false}, "soil_temp": {"water", false}, "air_temp": {"weather", false},
	"humidity": {"weather", false}, "solar": {"energy", true}, "cold_store": {"energy", false}, "machine_hours": {"assets", true},
	"other": {"water", false},
	// M10 sensor kinds
	"soil_ec": {"water", false}, "soil_ph": {"water", false}, "soil_nutrient": {"water", false},
	"water_pressure": {"water", false}, "water_ec": {"water", false}, "water_ph": {"water", false},
	"wind": {"weather", false}, "solar_radiation": {"weather", false}, "leaf_wetness": {"weather", false},
	"co2": {"weather", false}, "power": {"energy", false},
	"trunk_diameter": {"sensors", false}, "pest_count": {"sensors", false}, "door": {"sensors", false}, "smoke": {"sensors", false},
	// M10b: valve/pump state (0 off, 1 on)
	"actuator": {"sensors", false},
}

// Module returns the permission module of a kind ("" when unknown).
func Module(kind string) string { return Kinds[kind].Module }
