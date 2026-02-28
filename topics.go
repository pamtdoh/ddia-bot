package main

import (
	"fmt"
	"log"
	"math/rand"
	"os"
	"sort"

	"gopkg.in/yaml.v3"
)

type TopicFile struct {
	Topics []Topic `yaml:"topics"`
}

func LoadTopics(path string) []Topic {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("failed to read topics file: %v", err)
	}
	var tf TopicFile
	if err := yaml.Unmarshal(data, &tf); err != nil {
		log.Fatalf("failed to parse topics YAML: %v", err)
	}
	for i := range tf.Topics {
		tf.Topics[i].SortOrder = i
	}
	return tf.Topics
}

func SyncTopics(db *DB, topics []Topic) {
	for _, t := range topics {
		if err := db.UpsertTopic(t); err != nil {
			log.Printf("failed to upsert topic %s: %v", t.ID, err)
		}
		if err := db.EnsureTopicState(t.ID); err != nil {
			log.Printf("failed to ensure topic state %s: %v", t.ID, err)
		}
	}
	log.Printf("synced %d topics", len(topics))
}

// PickTopic selects a topic weighted by SR weight.
func PickTopic(db *DB) (*TopicWithState, error) {
	topics, err := db.GetAllTopicsWithState()
	if err != nil {
		return nil, err
	}
	if len(topics) == 0 {
		return nil, nil
	}

	// Recalculate weights for seen topics
	for i := range topics {
		if topics[i].TimesSeen > 0 {
			db.RecalcSRWeight(topics[i].ID)
		}
	}

	topics, err = db.GetAllTopicsWithState()
	if err != nil {
		return nil, err
	}

	totalWeight := 0.0
	for _, t := range topics {
		totalWeight += t.SRWeight
	}
	if totalWeight == 0 {
		return &topics[rand.Intn(len(topics))], nil
	}

	r := rand.Float64() * totalWeight
	cumulative := 0.0
	for i, t := range topics {
		cumulative += t.SRWeight
		if r <= cumulative {
			return &topics[i], nil
		}
	}

	return &topics[len(topics)-1], nil
}

// PickTopicForCard picks a topic for daily concept cards.
func PickTopicForCard(db *DB) (*TopicWithState, error) {
	topics, err := db.GetAllTopicsWithState()
	if err != nil {
		return nil, err
	}
	if len(topics) == 0 {
		return nil, nil
	}

	var unseen, seen []TopicWithState
	for _, t := range topics {
		if t.TimesSeen == 0 {
			unseen = append(unseen, t)
		} else {
			seen = append(seen, t)
		}
	}

	if len(unseen) > 0 && (len(seen) == 0 || rand.Float64() < 0.7) {
		return &unseen[rand.Intn(len(unseen))], nil
	}

	if len(seen) == 0 {
		return &unseen[rand.Intn(len(unseen))], nil
	}

	sort.Slice(seen, func(i, j int) bool {
		return seen[i].SRWeight > seen[j].SRWeight
	})

	totalWeight := 0.0
	for _, t := range seen {
		totalWeight += t.SRWeight
	}
	r := rand.Float64() * totalWeight
	cumulative := 0.0
	for i, t := range seen {
		cumulative += t.SRWeight
		if r <= cumulative {
			return &seen[i], nil
		}
	}
	return &seen[len(seen)-1], nil
}

// PickWeeklyQuizTopics selects topics for the weekly quiz.
func PickWeeklyQuizTopics(db *DB, count int) ([]TopicWithState, error) {
	topics, err := db.GetAllTopicsWithState()
	if err != nil {
		return nil, err
	}

	var seen []TopicWithState
	for _, t := range topics {
		if t.TimesSeen > 0 {
			seen = append(seen, t)
		}
	}
	if len(seen) == 0 {
		return nil, nil
	}

	sort.Slice(seen, func(i, j int) bool {
		return seen[i].SRWeight > seen[j].SRWeight
	})

	// Take top-N by SR weight (already sorted desc)
	if len(seen) > count {
		seen = seen[:count]
	}
	return seen, nil
}

// UpdateStreak recalculates and stores the current streak.
func UpdateStreak(db *DB) {
	streak := db.calcStreak()
	db.SetConfig("current_streak", fmt.Sprintf("%d", streak))
}
