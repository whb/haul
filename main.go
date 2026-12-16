package main

import (
	"flag"
	"log"
	"net/http"

	"haul/internal/db"
	"haul/internal/handlers"
	"haul/internal/server"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	data := flag.String("data", "data/haul.db", "sqlite database path")
	flag.Parse()

	database, err := db.Open(*data)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer database.Close()

	if err := db.SeedIfEmpty(database); err != nil {
		log.Fatalf("seed database: %v", err)
	}
	// 启动时为尚未清洗（或清洗算法版本较旧）的轨迹补齐清洗结果：原始数据保留，清洗结果独立落库
	if n, err := handlers.BackfillTrackCleaning(); err != nil {
		log.Fatalf("backfill track cleaning: %v", err)
	} else if n > 0 {
		log.Printf("track cleaning backfill finished: %d files", n)
	}
	if err := handlers.InitTemplates(); err != nil {
		log.Fatalf("init templates: %v", err)
	}

	log.Printf("HAUL fleet management running at http://localhost%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, server.New()))
}
