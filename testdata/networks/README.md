# Test networks

`rondebosch/network.net.xml.gz` is a SUMO network of about 2 km² around Main Road,
Rondebosch, Cape Town (WGS84 box 18.462,-33.968 to 18.480,-33.955). It was built
with SUMO 1.28 `netconvert` from an OpenStreetMap extract, using the default
import options of this project with left-hand traffic.

Map data © OpenStreetMap contributors, available under the Open Data Commons Open
Database License (ODbL): https://www.openstreetmap.org/copyright

`capetown-cbd/source.osm.xml.gz` is the OpenStreetMap extract (Overpass, retrieved
2026-10-27) of the Cape Town CBD network used by the tutorials, and `area.geojson`
its import polygon (1.42 km²). The MCP server's end-to-end test imports it and
applies the sample agency files in `internal/trafficmcp/testdata/capetown-cbd`.
