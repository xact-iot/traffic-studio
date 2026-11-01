# TRAFFIC SIMULATION STUDIO

## Overview

This project will create an integrated workbench for traffic simulation, traffic control algorithms and traffic digital twins. the main features are
    
   - Automated import of traffic networks.
   - Simulation control
   - Scenario management
   - Control API or UTMC interface
   - Live data inputs for digital twin display
   - UI with real time simulated vehicle display, other traffic engineer displays (time/distace diagrams, green wave, etc)
   - Build on top of the XACT IOT server
   - The result of this project must be a professional, production ready tool

Note: in many ways the architecture of the project 'fleet-tracking' has simalarities to 'traffic-studio' at it is also built as an application on the XACT IOT server.

Server side code must be written in Go.

## Target users

   - Traffic engineers to test 'what if' scenarios, such as creating a road blockage.
   - Software engineers or students testing new control algorithms
   - It is not a traffic planning tool. It is strictly for optimizing existing networks.

A similar commercial product is https://www.cubic.com/transportation/products/intelligent-transportation-solutions/intersection-optimization/synchro-studio


## System components

   - XACT server
   - traffic-studio, a driver for XACT IOT that provides the features defined in this document.
   - Traffic plugin widget, provides the UI for xact-iot.
   - Field device adapters for SUMO and in future, UTMC. Basically reading detector inputs and outputing traffic light stage data.
   - Control algorithm adapters, gives access to real time detector data, outputs the intersection stage data. 
   - Street data adapters, Traci for Sumo, UTMC for physical controllers.
   - SUMO for the simulation engine.
   - Openstreetmap, (OSM) provides the raw data for the road networks
   - OSM Utility programs, for converting OSM data to SUMO format.

## Concepts
   - Different traffic networks can be defined (cities or subareas) 
   - Within a network, different scenarios can be defined, e.g. morning peak, weekend etc.

## UI

    - Provided as a plugin widget to XACT. Written in plain Javascript
    - The UI will be expanded as the project is developed
    - Initially a menu bar at the top with File -> Import, Simulate - Start, Stop
    - An easy way to compare scenarios when different control adapters are used. Compare congestion, travel times, flows etc

    The UI widget can either communicate with the traffic-studio module via dedicated NATS topics (as done by fleet-traacking), or via a REST API. The REST API requests will be proxied to the traffic-studio module and these URLs must have a unique leading element for easy identification by the proxy.

# SUMO

    - Install the latest Sumo from https://sumo.dlr.de/docs/Downloads.php
    - Do not install the docker image.
    - Install only the simulation engine and the netconvert utility if possible, no need to install the UI.

## Import Pipeline

Configures the .xml files used SUMO from Openstreetmap (OSM)

    - The UI displays a OSM map and the user selects an area. 
    - The data is downloaded and saved as a .osm or .osm.xml file
    - The netconvert CLI utility converts this to SUMO net.xml file
    - Each area's files are held in separate directories.
    - Default routes and traffic usage must be created so that a simulation can be run immediately. Routes can be calculated from  demographcs, e.g. residential areas and business areas.
    - Editing features to add/change routes and traffic usage.
    - Editing features to create new scenarios.
    - Intersection editor, place and name traffic lights, detectors, stage properties: physical traffic flows, demand dependent etc..

## Useful traffic related data

    The system must calculate, or retrieve, other useful information that could be used by the control adapters or for display on the UI. The origin of this data depends could be calculated from data retrieved from the detector data, or from online tracking, such as from the TomTom API

    - Congestion on at an intersection approach
    - Travel time
    - Traffic volumes

## Simulation

    - Display the default overview for the simulated area, a OSM tiled map.
    - XACT connects to SUMO using Traci and subscribes for updates
    - XACT updates the map in real time showing vehicles, traffic lights, pedestrians and bicycles.
    - The UI shows each vehicle with an appropriate icon and in the correct geographical position and heading. Individual vehicles are visible at an appropriate zoom level.
    - It must be possible to create traffic incidents, accidents, roadworks etc to test the control algorithm responses.

## Digital twin

    Similar to simulation mode as far as the UI is concerned but instead of vehicle and detector data coming from SUMO, an adapter fetches it in real time, e.g. via UTMC. Other adapters may be included in the future, such as camera sensors.

# Documentation

- [Feature specification](docs/feature-specification.md)
- [Implementation status (Phases 1 and 2)](docs/implementation-status.md)
- [Control Adapter Protocol (CAP v1)](docs/cap/README.md)
- [Installation guide](docs/installation-guide.md): release packages, install, configure, register in XACT, run, back up
- [User guide](docs/user-guide.md)
- [Default demand method](docs/demand-quick-method.md)
- [Sizing benchmark](docs/benchmark.md)

Development: `dev/run-dev.sh` runs the service with a browser harness at http://127.0.0.1:8093/traffic/dev/ (no XACT needed). `go test ./...` runs the tests; the integration tests need SUMO 1.28 and the OSM extract from the sibling `sumo-experiments` project.

# MCP

A MCP server will be useful for setting up a network after being imported from OSM, especially for matching the network to the traffic agency's current records. Agency data is typically available in one of different formats, possibly CSV, text tables, spreadsheet, JSON... The LLM must interpret and normalise these to a format suitable for the MCP server.

A LLM can use the MCP to
- Check for possible improvements, e.g. intersections on the network boundaries instead of inside the selected boundary.
- Find and fix obvious errors.
- Change intersection and detector ID's to match the Agency's existing naming. Provide the LLM with an agency file that connects intersection names with agency ID's.
- Change intersection stages and names to match the agency's existing allocations. Update an intersections timing (min greens, etc) from an agency file.
- Import an agency's current plans from an agency file.